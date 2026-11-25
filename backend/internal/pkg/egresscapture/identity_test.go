package egresscapture

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
)

func TestReadIdentityRecordsPresenceAndOnlyAllowedValues(t *testing.T) {
	headers := http.Header{
		"x-claude-code-session-id": {"header-session"},
		"Authorization":            {"Bearer confidential"},
		"X-Client-Request-Id":      {"sk-secret"},
	}
	body := []byte(`{"metadata":{"user_id":"{\"device_id\":\"device-1\",\"session_id\":\"session-1\",\"account_uuid\":\"\",\"unlisted\":\"private\"}"},"messages":[{"role":"user","content":"private prompt"}]}`)
	got := readIdentity(headers, body, true)
	if field := got.Body["metadata.user_id.session_id"]; field.State != "present" || len(field.Values) != 1 || field.Values[0] != "session-1" {
		t.Fatalf("unexpected session: %#v", field)
	}
	if field := got.Body["metadata.user_id.account_uuid"]; len(field.Values) != 1 || field.Values[0] != "" {
		t.Fatalf("expected explicit empty account ID: %#v", field)
	}
	if got.Header["thread-id"].State != "absent" || got.Header["x-client-request-id"].State != "present" ||
		len(got.Header["x-client-request-id"].Values) != 0 {
		t.Fatal("unexpected header presence")
	}
	encoded, err := json.Marshal(got)
	if err != nil || strings.Contains(string(encoded), "private") || strings.Contains(string(encoded), "secret") ||
		strings.Contains(string(encoded), "Authorization") {
		t.Fatal("projection included data outside the allowlist")
	}
	unknown := readIdentity(headers, nil, false)
	if unknown.Body["session_id"].State != "unobserved" || unknown.Header["thread-id"].State != "absent" {
		t.Fatal("unobserved body confused with absent header")
	}
}

func TestReadIdentityWithLegacyMetadata(t *testing.T) {
	const session = "c2540754-53ba-4aaf-9a5e-5e378cddf216"
	body := []byte(`{"metadata":{"user_id":"user_` + strings.Repeat("a", 64) + `_account__session_` + session + `"}}`)
	got := readIdentity(nil, body, true)
	field := got.Body["metadata.user_id.session_id"]
	if len(field.Values) != 1 || field.Values[0] != session {
		t.Fatalf("unexpected legacy session: %#v", field)
	}
}

func TestReadIdentityStructuredIDsAndReasons(t *testing.T) {
	headers := http.Header{
		"X-Codex-Turn-Metadata": {`{"thread_id":"thread/完整值","turn_id":"turn + two","instruction":"do not export"}`},
		"X-Request-Id":          {"Bearer do-not-export"},
	}
	body := []byte(`{"client_metadata":{"x-codex-turn-metadata":"{\"thread_id\":\"body/thread\",\"turn_id\":\"new-turn\",\"payload\":\"do not export\"}"},"metadata":{"user_id":"{\"user_id\":\"真实用户#1\"}"}}`)
	got := readIdentity(headers, body, true)
	for name, field := range map[string]struct {
		value identityValue
		want  string
	}{
		"header":    {got.Header["x-codex-turn-metadata.thread_id"], "thread/完整值"},
		"body":      {got.Body["client_metadata.x-codex-turn-metadata.thread_id"], "body/thread"},
		"anthropic": {got.Body["metadata.user_id.user_id"], "真实用户#1"},
	} {
		if len(field.value.Values) != 1 || field.value.Values[0] != field.want {
			t.Fatalf("%s projection = %#v", name, field.value)
		}
	}
	if got.Header["x-request-id"].Reason != "credential_like" ||
		got.Body["metadata.user_id"].Reason != "structured_id_fields_logged" {
		t.Fatal("missing reason for present fields without a scalar ID")
	}
	encoded, _ := json.Marshal(got)
	if strings.Contains(string(encoded), "do not export") || strings.Contains(string(encoded), "do-not-export") {
		t.Fatal("unlisted contents or credentials leaked")
	}
}

func TestReadIdentityOverPriorPayloadCaptureLimit(t *testing.T) {
	body := []byte(`{"input":"` + strings.Repeat("x", maxBodyBytes) + `","session_id":"session-after-long-input"}`)
	req, err := http.NewRequest("POST", "https://example.test/v1/responses", strings.NewReader(string(body)))
	if err != nil {
		t.Fatal(err)
	}
	raw, reason := readIdentityBody(req)
	if reason != "" {
		t.Fatal(reason)
	}
	projected := snapshotIdentityBody(raw, reason)
	session := projected["session_id"]
	if len(session.Values) != 1 || session.Values[0] != "session-after-long-input" {
		t.Fatalf("missing session in an accepted long request: %#v", session)
	}
}
