package service

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"unicode"

	"github.com/tidwall/gjson"
	"github.com/tidwall/sjson"
)

const claudeBillingHeaderPrefix = "x-anthropic-billing-header:"

var claudeReportedBaseVersion = regexp.MustCompile(`^([0-9]{1,10}\.[0-9]{1,10}\.[0-9]{1,10})(?:$|[.+-])`)

// ClaudeAttributionObservation contains only bounded, client-reported values for
// operations logs. Neither the User-Agent nor the body proves client identity.
type ClaudeAttributionObservation struct {
	Header               string  `json:"header,omitempty"`
	UserAgentVersion     string  `json:"ua_version,omitempty"`
	BillingVersion       string  `json:"cc_version,omitempty"`
	Entrypoint           string  `json:"cc_entrypoint,omitempty"`
	Subagent             string  `json:"cc_is_subagent,omitempty"`
	HasPromptID          bool    `json:"has_cc_prompt_id"`
	PromptIndex          *uint32 `json:"cc_prompt_index,omitempty"`
	TurnIndex            *uint32 `json:"cc_turn_index,omitempty"`
	TurnOrigin           string  `json:"cc_turn_origin,omitempty"`
	HasPreviousRequestID bool    `json:"has_cc_prev_req"`
	HasContentHash       bool    `json:"has_cch"`
}

// ObserveClaudeAttribution reads only attribution lines in the first Messages
// system text block. Raw prompt/previous request IDs, content hashes, version
// suffixes and unrecognized free-form strings never enter the observation.
func ObserveClaudeAttribution(body []byte, ua string) ClaudeAttributionObservation {
	o := ClaudeAttributionObservation{}
	if base := ExtractCLIVersion(ua); len(base) <= 32 {
		o.UserAgentVersion = base
	}
	system := gjson.GetBytes(body, "system")
	if !system.IsArray() {
		return o
	}
	first := system.Get("0")
	if first.Get("type").Str != "text" {
		return o
	}
	text := first.Get("text")
	if text.Type != gjson.String {
		return o
	}
	for line := range strings.SplitSeq(text.Str, "\n") {
		fields, ok := strings.CutPrefix(strings.TrimSpace(line), claudeBillingHeaderPrefix)
		if !ok {
			continue
		}
		if o.Header != "" {
			return ClaudeAttributionObservation{Header: "ambiguous", UserAgentVersion: o.UserAgentVersion}
		}
		o.Header = "present"
		for field := range strings.SplitSeq(fields, ";") {
			name, value, _ := strings.Cut(field, "=")
			value = strings.TrimSpace(value)
			switch strings.TrimSpace(name) {
			case "cc_version":
				if m := claudeReportedBaseVersion.FindStringSubmatch(value); len(m) == 2 {
					o.BillingVersion = m[1]
				}
			case "cc_entrypoint":
				o.Entrypoint = reportedClaudeEnum(value, "cli")
			case "cc_is_subagent":
				if o.Subagent != "" || (value != "true" && value != "false") {
					o.Subagent = "invalid"
				} else {
					o.Subagent = value
				}
			case "cc_prompt_id":
				o.HasPromptID = value != ""
			case "cc_prompt_index":
				o.PromptIndex = reportedClaudeIndex(value)
			case "cc_turn_index":
				o.TurnIndex = reportedClaudeIndex(value)
			case "cc_turn_origin":
				o.TurnOrigin = reportedClaudeEnum(value, "human")
			case "cc_prev_req":
				o.HasPreviousRequestID = value != ""
			case "cch":
				o.HasContentHash = value != ""
			}
		}
	}
	return o
}

func reportedClaudeEnum(value, known string) string {
	if value == known {
		return known
	}
	return "unknown"
}

func reportedClaudeIndex(value string) *uint32 {
	n, err := strconv.ParseUint(value, 10, 32)
	if err != nil {
		return nil
	}
	i := uint32(n)
	return &i
}

// hasClaudeBillingAttribution recognizes billing lines without assuming a
// particular client, entrypoint, or set of optional metadata fields.
func hasClaudeBillingAttribution(body []byte) bool {
	hasLine := func(text gjson.Result) bool {
		if text.Type != gjson.String {
			return false
		}
		for line := range strings.SplitSeq(text.Str, "\n") {
			if strings.HasPrefix(strings.TrimSpace(line), claudeBillingHeaderPrefix) {
				return true
			}
		}
		return false
	}
	system := gjson.GetBytes(body, "system")
	if !system.IsArray() {
		return hasLine(system)
	}
	found := false
	system.ForEach(func(_, block gjson.Result) bool {
		found = block.Get("type").Str == "text" && hasLine(block.Get("text"))
		return !found
	})
	return found
}

// finalizeClaudeClientAttribution normalizes the outgoing billing entrypoint
// and refreshes hashes using the first user text and reported base version.
func finalizeClaudeClientAttribution(outbound []byte) ([]byte, error) {
	// outbound remains immutable while these JSON views are in use.
	root := gjson.Parse(openAIWSPayloadStringView(outbound))
	if err := checkHaikuRoutingKeys(root, "system", "messages"); err != nil {
		return nil, err
	}
	system := root.Get("system")
	// Message thread continuations inherit their system from the first turn.
	// Adding one to an otherwise valid continuation would make it invalid.
	if root.Get("thread.type").Str == "continue" && !system.Exists() {
		return outbound, nil
	}
	contentHash, versionSample := claudeBillingMessageDigest(root.Get("messages"))

	// Patch only affected strings, preserving block order and exact values of
	// unrelated properties, including large integers and original JSON escapes.
	var patched []byte
	cursor := 0
	found := false
	updateText := func(value gjson.Result) {
		if value.Type != gjson.String {
			return
		}
		text, hasBilling := withClaudeBillingHashes(value.Str, contentHash, versionSample)
		found = found || hasBilling
		if text == value.Str {
			return
		}
		if patched == nil {
			patched = make([]byte, 0, len(outbound)+32)
		}
		patched = append(patched, outbound[cursor:value.Index]...)
		patched = gjson.AppendJSONString(patched, text)
		cursor = value.Index + len(value.Raw)
	}
	if system.IsArray() {
		for _, block := range system.Array() {
			if err := checkHaikuRoutingKeys(block, "type", "text"); err != nil {
				return nil, err
			}
			if block.Get("type").Str == "text" {
				updateText(block.Get("text"))
			}
		}
	} else {
		updateText(system)
	}
	if patched != nil {
		return append(patched, outbound[cursor:]...), nil
	}
	if found {
		return outbound, nil
	}

	// A newly created billing block uses the same entrypoint as existing blocks.
	// Other optional metadata remains supplied by its existing owner.
	billing := gjson.AppendJSONString([]byte(`[{"type":"text","text":`), claudeBillingHeaderPrefix+" cc_entrypoint=cli; cch="+contentHash+";")
	billing = append(billing, '}')
	switch {
	case system.IsArray():
		if len(system.Array()) > 0 {
			billing = append(billing, ',')
		}
		billing = append(billing, system.Raw[1:]...)
	case system.Type == gjson.String:
		if system.Str != "" {
			billing = append(billing, `,{"type":"text","text":`...)
			billing = append(billing, system.Raw...)
			billing = append(billing, '}')
		}
		billing = append(billing, ']')
	case system.Type == gjson.Null:
		billing = append(billing, ']')
	default:
		return nil, fmt.Errorf("system must be a string or an array")
	}
	return sjson.SetRawBytes(outbound, "system", billing)
}

// Text blocks in the first user message are hashed in order without inserting
// separators. Images and nested tool results are not top-level message text.
func claudeBillingMessageDigest(messages gjson.Result) (contentHash, versionSample string) {
	hash := sha256.New()
	var prefix [21]rune
	prefixLength := 0
	writeText := func(text string) {
		hash.Write([]byte(text))
		// The supplied algorithm indexes Unicode characters, including across
		// adjacent text blocks. Only the first 21 characters are sampled.
		if prefixLength == len(prefix) {
			return
		}
		for _, character := range text {
			prefix[prefixLength] = character
			prefixLength++
			if prefixLength == len(prefix) {
				break
			}
		}
	}
	messages.ForEach(func(_, message gjson.Result) bool {
		if message.Get("role").Str != "user" {
			return true
		}
		content := message.Get("content")
		if content.Type == gjson.String {
			writeText(content.Str)
		} else if content.IsArray() {
			content.ForEach(func(_, block gjson.Result) bool {
				if block.Get("type").Str == "text" {
					writeText(block.Get("text").Str)
				}
				return true
			})
		}
		return false
	})
	var digest [sha256.Size]byte
	hash.Sum(digest[:0])
	var encoded [6]byte
	hex.Encode(encoded[:], digest[:3])
	sample := [3]rune{'0', '0', '0'}
	for i, index := range [...]int{4, 7, 20} {
		if index < prefixLength {
			sample[i] = prefix[index]
		}
	}
	return string(encoded[:5]), string(sample[:])
}

// Only complete billing lines are updated; inline prompt text is untouched.
func withClaudeBillingHashes(text, contentHash, versionSample string) (string, bool) {
	if !strings.Contains(text, claudeBillingHeaderPrefix) {
		return text, false
	}
	lines := strings.Split(text, "\n")
	found := false
	for i, line := range lines {
		indent, fields, ok := strings.Cut(line, claudeBillingHeaderPrefix)
		if !ok || strings.TrimSpace(indent) != "" {
			continue
		}
		found = true
		fields, hasCR := strings.CutSuffix(fields, "\r")
		var updated strings.Builder
		written := false
		entrypointWritten := false
		for field := range strings.SplitAfterSeq(fields, ";") {
			value, terminated := strings.CutSuffix(field, ";")
			name, fieldValue, assigned := strings.Cut(value, "=")
			if strings.TrimSpace(name) == "cc_entrypoint" {
				if entrypointWritten {
					continue
				}
				whitespace := value[:len(value)-len(strings.TrimLeftFunc(value, unicode.IsSpace))]
				updated.WriteString(whitespace + "cc_entrypoint=cli")
				if terminated {
					updated.WriteByte(';')
				}
				entrypointWritten = true
				continue
			}
			if strings.TrimSpace(name) == "cc_version" && assigned {
				if base := claudeReportedBaseVersion.FindStringSubmatch(strings.TrimSpace(fieldValue)); len(base) == 2 {
					updated.WriteString(name + "=" + base[1] + "." + computeBillingVersionSuffix(versionSample, base[1]))
					if terminated {
						updated.WriteByte(';')
					}
					continue
				}
			}
			if strings.TrimSpace(name) != "cch" {
				updated.WriteString(field)
				continue
			}
			if written {
				continue
			}
			whitespace := value[:len(value)-len(strings.TrimLeftFunc(value, unicode.IsSpace))]
			updated.WriteString(whitespace + "cch=" + contentHash)
			if terminated {
				updated.WriteByte(';')
			}
			written = true
		}
		fields = updated.String()
		appendField := func(value string) {
			fields = strings.TrimRightFunc(fields, unicode.IsSpace)
			if fields != "" && !strings.HasSuffix(fields, ";") {
				fields += ";"
			}
			fields += " " + value + ";"
		}
		if !written {
			appendField("cch=" + contentHash)
		}
		if !entrypointWritten {
			appendField("cc_entrypoint=cli")
		}
		lines[i] = indent + claudeBillingHeaderPrefix + fields
		if hasCR {
			lines[i] += "\r"
		}
	}
	if !found {
		return text, false
	}
	return strings.Join(lines, "\n"), true
}
