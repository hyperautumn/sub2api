// Package egresscapture records authenticated upstream exchanges in PostgreSQL.
package egresscapture

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/pkg/ctxkey"
	"github.com/Wei-Shaw/sub2api/internal/pkg/logger"
	"go.uber.org/zap"
)

const (
	maxBodyBytes = 256 << 20
	maxInFlight  = 128
)

type contextKey struct{}
type attemptKey struct{}

type recorder struct {
	keyID     int64
	allKeys   bool
	retention time.Duration
	db        *sql.DB
	slots     chan struct{}
	done      chan *Attempt
	buffered  atomic.Int64
}

type captureScope struct {
	recorder *recorder
	keyID    int64
}

var active atomic.Pointer[recorder]

// Configure supports all authenticated keys or the original single-key rollout.
func Configure(db *sql.DB) {
	keyID, err := strconv.ParseInt(strings.TrimSpace(os.Getenv("SUB2API_EGRESS_CAPTURE_API_KEY_ID")), 10, 64)
	allKeys, _ := strconv.ParseBool(strings.TrimSpace(os.Getenv("SUB2API_EGRESS_CAPTURE_ALL_KEYS")))
	if db == nil || (!allKeys && (err != nil || keyID <= 0)) {
		return
	}
	hours, err := strconv.ParseInt(strings.TrimSpace(os.Getenv("SUB2API_EGRESS_CAPTURE_RETENTION_HOURS")), 10, 32)
	if err != nil || hours <= 0 {
		hours = 24
	}
	r := &recorder{keyID: keyID, allKeys: allKeys, retention: time.Duration(hours) * time.Hour,
		db: db, slots: make(chan struct{}, maxInFlight), done: make(chan *Attempt, maxInFlight)}
	if active.CompareAndSwap(nil, r) {
		go r.run()
		logger.L().Info("egress_payload_capture_enabled", zap.Bool("all_keys", allKeys), zap.Int64("api_key_id", keyID), zap.Int64("retention_hours", hours))
	}
}

// WithVerifiedKey must only run after normal API-key authentication succeeds.
func WithVerifiedKey(req *http.Request, keyID int64) *http.Request {
	r := active.Load()
	if r == nil || keyID <= 0 || (!r.allKeys && r.keyID != keyID) {
		return req
	}
	return req.WithContext(context.WithValue(req.Context(), contextKey{}, captureScope{recorder: r, keyID: keyID}))
}

type captureBody struct {
	io.ReadCloser
	tap  *collected
	done func()
}

func (b *captureBody) Read(p []byte) (int, error) {
	n, err := b.ReadCloser.Read(p)
	if n > 0 {
		b.tap.add(p[:n])
	}
	if errors.Is(err, io.EOF) {
		b.tap.markComplete()
	}
	if err != nil && b.done != nil {
		b.done()
	}
	return n, err
}

func (b *captureBody) Close() error {
	err := b.ReadCloser.Close()
	if b.done != nil {
		b.done()
	}
	return err
}

type Attempt struct {
	owner          *recorder
	once           sync.Once
	started        time.Time
	apiKeyID       int64
	accountID      int64
	gatewayID      string
	clientID       string
	endpoint       string
	method         string
	request        collected
	requestHeader  http.Header
	requestSize    int64
	response       collected
	responseHeader http.Header
	responseSize   int64
	status         int
	failure        string
}

func begin(ctx context.Context, accountID int64, method string, target *url.URL, headers http.Header) *Attempt {
	if target == nil || accountID <= 0 {
		return nil
	}
	scope, ok := ctx.Value(contextKey{}).(captureScope)
	if !ok {
		return nil
	}
	gatewayID, _ := ctx.Value(ctxkey.RequestID).(string)
	clientID, _ := ctx.Value(ctxkey.ClientRequestID).(string)
	if gatewayID == "" && clientID == "" {
		return nil
	}
	r := scope.recorder
	select {
	case r.slots <- struct{}{}:
	default:
		logger.L().Warn("egress_payload_capture_queue_full", zap.Int64("api_key_id", scope.keyID), zap.String("request_id", gatewayID), zap.Int64("account_id", accountID))
		return nil
	}
	a := &Attempt{
		owner: r, apiKeyID: scope.keyID, started: time.Now(), accountID: accountID, gatewayID: gatewayID, clientID: clientID,
		method: method, requestSize: -1, responseSize: -1,
		requestHeader: captureHeaders(headers, r.allKeys),
		request:       collected{owner: r}, response: collected{owner: r},
	}
	a.endpoint = captureURL(target, r.allKeys)
	return a
}

// StartHTTP takes a snapshot of the request handed to the upstream transport.
// Bodies without GetBody are observed as the transport reads them.
func StartHTTP(req *http.Request, accountID int64) (*http.Request, *Attempt) {
	if req == nil {
		return req, nil
	}
	if traced, _ := req.Context().Value(attemptKey{}).(bool); traced {
		return req, nil
	}
	a := begin(req.Context(), accountID, req.Method, req.URL, req.Header)
	if a == nil {
		return req, nil
	}
	req = req.WithContext(context.WithValue(req.Context(), attemptKey{}, true))
	a.requestSize = req.ContentLength
	if req.Body == nil || req.Body == http.NoBody {
		a.request.markComplete()
		return req, a
	}
	if req.GetBody != nil {
		if body, err := req.GetBody(); err == nil {
			_, readErr := io.Copy(&a.request, body)
			_ = body.Close()
			if readErr == nil {
				a.request.markComplete()
			}
			return req, a
		}
	}
	cloned := req.Clone(req.Context())
	cloned.Body = &captureBody{ReadCloser: req.Body, tap: &a.request}
	return cloned, a
}

// AttachHTTP observes the decoded body the gateway receives without changing
// bytes, timing, cancellation, or whether the caller drains the stream.
func (a *Attempt) AttachHTTP(resp *http.Response, err error) {
	if a == nil {
		return
	}
	if err != nil {
		a.failure = fmt.Sprintf("%T", err)
	}
	if resp == nil {
		a.finish()
		return
	}
	a.status = resp.StatusCode
	a.responseHeader = captureHeaders(resp.Header, a.owner.allKeys)
	a.responseSize = resp.ContentLength
	if resp.Body == nil || resp.Body == http.NoBody {
		a.response.markComplete()
		a.finish()
		return
	}
	resp.Body = &captureBody{ReadCloser: resp.Body, tap: &a.response, done: a.finish}
}

func (a *Attempt) finish() {
	a.once.Do(func() {
		a.owner.done <- a
	})
}

func (r *recorder) run() {
	ticker := time.NewTicker(time.Hour)
	defer ticker.Stop()
	for {
		select {
		case a := <-r.done:
			r.save(a)
			<-r.slots
		case <-ticker.C:
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			_, _ = r.db.ExecContext(ctx, "DELETE FROM grafana_sub2api.egress_payloads WHERE expires_at <= now()")
			cancel()
		}
	}
}

func (r *recorder) save(a *Attempt) {
	defer a.request.release()
	defer a.response.release()
	request := a.request.describe(a.requestSize, a.requestHeader)
	response := a.response.describe(a.responseSize, a.responseHeader)
	if a.request.reason != "" || a.response.reason != "" {
		logger.L().Warn("egress_payload_capture_incomplete", zap.String("request_id", a.gatewayID),
			zap.Int64("api_key_id", a.apiKeyID), zap.Int64("account_id", a.accountID),
			zap.String("request_capture_error", a.request.reason), zap.String("response_capture_error", a.response.reason))
	}
	requestJSON, reqErr := json.Marshal(request)
	responseJSON, respErr := json.Marshal(response)
	if reqErr != nil || respErr != nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_, err := r.db.ExecContext(ctx, `INSERT INTO grafana_sub2api.egress_payloads
		(created_at, expires_at, gateway_id, client_id, api_key_id, account_id, method, url, status_code, failure,
		 request_json, response_json)
		VALUES ($1, $2, NULLIF($3,''), NULLIF($4,''), $5, $6, $7, $8, NULLIF($9,0), NULLIF($10,''),
		        $11::jsonb, $12::jsonb)`,
		a.started, a.started.Add(r.retention), a.gatewayID, a.clientID, a.apiKeyID, a.accountID, a.method, a.endpoint, a.status, a.failure,
		string(requestJSON), string(responseJSON))
	if err != nil {
		// The error text or statement parameters may contain payload fragments.
		logger.L().Warn("egress_payload_capture_persist_failed", zap.String("request_id", a.gatewayID), zap.Int64("api_key_id", a.apiKeyID), zap.Int64("account_id", a.accountID))
	}
}
