package egresscapture

import (
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"
	"sync"
)

const (
	inlineBodyBytes  = 64 << 10
	maxBufferedBytes = 3 << 30
)

type collected struct {
	mu       sync.Mutex
	owner    *recorder
	body     []byte
	file     *os.File
	total    int64
	reserved int64
	complete bool
	sealed   bool
	reason   string
}

func (b *collected) Write(p []byte) (int, error) {
	b.add(p)
	return len(p), nil
}

func (b *collected) add(p []byte) {
	if len(p) == 0 {
		return
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.sealed {
		return
	}
	b.total += int64(len(p))
	if b.reason != "" {
		return
	}
	if b.total > maxBodyBytes {
		b.reason = "size_limit"
		b.discard()
		return
	}
	if b.owner != nil {
		reserved := int64(len(p))
		if b.owner.buffered.Add(reserved) > maxBufferedBytes {
			b.owner.buffered.Add(-reserved)
			b.reason = "spool_capacity"
			b.discard()
			return
		}
		b.reserved += reserved
	}
	if b.file == nil {
		if b.total <= inlineBodyBytes {
			b.body = append(b.body, p...)
			return
		}
		file, err := os.CreateTemp("", "sub2api-payload-*")
		if err != nil {
			b.reason = "spool_open_error"
			b.discard()
			return
		}
		b.file = file
		if _, err := file.Write(b.body); err != nil {
			b.reason = "spool_write_error"
			b.discard()
			return
		}
		b.body = nil
	}
	if _, err := b.file.Write(p); err != nil {
		b.reason = "spool_write_error"
		b.discard()
	}
}

func (b *collected) markComplete() {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.complete = true
}

func (b *collected) snapshot(expected int64) ([]byte, int64, bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.sealed = true
	if b.reason != "" {
		return nil, b.total, false
	}
	complete := b.complete || (expected >= 0 && b.total == expected)
	if b.file == nil {
		return b.body, b.total, complete
	}
	data := make([]byte, b.total)
	if _, err := io.ReadFull(io.NewSectionReader(b.file, 0, b.total), data); err != nil {
		b.reason = "spool_read_error"
		return nil, b.total, false
	}
	return data, b.total, complete
}

func (b *collected) describe(expected int64, headers http.Header) map[string]any {
	data, total, complete := b.snapshot(expected)
	result := describeBody(data, total, complete, headers)
	b.mu.Lock()
	defer b.mu.Unlock()
	b.sealed = true
	if b.reason != "" {
		result["format"] = b.reason
	}
	return result
}

func (b *collected) release() {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.discard()
}

func (b *collected) discard() {
	b.body = nil
	if b.file != nil {
		_ = b.file.Close()
		_ = os.Remove(b.file.Name())
		b.file = nil
	}
	if b.owner != nil {
		b.owner.buffered.Add(-b.reserved)
		b.reserved = 0
	}
}

func captureHeaders(headers http.Header, allKeys bool) http.Header {
	saved := headers.Clone()
	if !allKeys {
		return saved
	}
	for name := range saved {
		lower := strings.ToLower(name)
		if strings.Contains(lower, "auth") || strings.Contains(lower, "secret") || strings.Contains(lower, "token") ||
			strings.Contains(lower, "cookie") || strings.Contains(lower, "api-key") || strings.Contains(lower, "apikey") ||
			strings.Contains(lower, "password") || strings.Contains(lower, "credential") {
			saved[name] = []string{"[REDACTED]"}
		}
	}
	return saved
}

func captureURL(target *url.URL, allKeys bool) string {
	if !allKeys {
		return target.String()
	}
	return (&url.URL{Scheme: target.Scheme, Host: target.Host, Path: target.Path, RawPath: target.RawPath}).String()
}
