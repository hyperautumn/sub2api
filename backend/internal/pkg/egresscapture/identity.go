package egresscapture

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/Wei-Shaw/sub2api/internal/pkg/ctxkey"
	"github.com/Wei-Shaw/sub2api/internal/pkg/logger"
	"github.com/tidwall/gjson"
	"go.uber.org/zap"
)

type identityScopeKey struct{}
type usageIdentityTurnKey struct{}

var identityKeyID, _ = strconv.ParseInt(strings.TrimSpace(os.Getenv("SUB2API_EGRESS_IDENTITY_KEY_ID")), 10, 64)
var identityAllKeys, _ = strconv.ParseBool(os.Getenv("SUB2API_EGRESS_IDENTITY_CLIENTS"))
var legacyMetadataIdentity = regexp.MustCompile(`^user_([a-fA-F0-9]{64})_account_([a-fA-F0-9-]*)_session_([a-fA-F0-9-]{36})$`)
var credentialIdentity = regexp.MustCompile(`(?i)(?:^|[^a-z0-9])(?:bearer\s|basic\s|sk-|rk-|ya29\.|gh[pousr]_|github_pat_|xox[baprs]-|eyJ[a-z0-9_-]+\.|AKIA[A-Z0-9]{16}|ASIA[A-Z0-9]{16})`)

var identityHeaders = []string{
	"x-claude-code-session-id", "session-id", "session_id", "x-session-id",
	"thread-id", "thread_id", "x-thread-id", "conversation_id", "conversation-id", "x-conversation-id",
	"x-client-user-id", "x-openai-client-user-id", "openai-client-user-id", "x-user-id", "user-id", "user_id",
	"x-client-request-id", "client-request-id", "x-request-id", "request-id", "x-openai-request-id",
	"x-codex-installation-id", "x-codex-window-id", "x-codex-turn-id", "x-codex-turn-metadata",
	"chatgpt-account-id", "anthropic-organization-id", "x-account-id", "installation-id", "device-id",
	"request_id", "client_request_id", "x-oai-request-id", "openai-request-id", "anthropic-request-id",
	"x-device-id", "x-installation-id", "x-window-id", "x-turn-id", "x-parent-thread-id", "x-correlation-id",
}

var identityIDs = []string{
	"session_id", "thread_id", "conversation_id", "user", "user_id", "request_id", "client_request_id",
	"turn_id", "parent_thread_id", "window_id", "installation_id", "device_id", "account_id", "account_uuid",
	"organization_id", "x-codex-installation-id", "x-codex-window-id", "x-client-request-id",
	"agent_id", "subagent_id", "client_id", "message_id", "response_id", "previous_response_id", "trace_id",
	"correlation_id", "requestId", "sessionId", "threadId", "conversationId", "userId", "clientRequestId",
	"deviceId", "installationId", "accountId", "turnId", "windowId",
}

var identityProviderHeaders = []string{"request-id", "x-request-id", "x-oai-request-id", "x-openai-request-id",
	"openai-request-id", "x-amzn-requestid", "x-amzn-request-id", "anthropic-request-id"}

type identityValue struct {
	State  string   `json:"state"`
	Values []string `json:"values,omitempty"`
	Reason string   `json:"reason,omitempty"`
}

type IdentityHeaders map[string]identityValue

type identitySnapshot struct {
	Header IdentityHeaders          `json:"header"`
	Body   map[string]identityValue `json:"body"`
}

type identityTurn struct {
	number   uint64
	snapshot identitySnapshot
}

type identityScope struct {
	keyID, groupID int64
	gatewayID      string
	clientID       string
	app            string
	inboundPath    string
	ws             bool
	turn           atomic.Pointer[identityTurn]
	attempts       atomic.Uint64
}

func identityApplication(agent string) string {
	agent = strings.ToLower(agent)
	switch {
	case strings.Contains(agent, "codex"):
		return "Codex"
	case strings.Contains(agent, "claude-code"), strings.Contains(agent, "claude-cli"),
		strings.Contains(agent, "claude-desktop"), strings.Contains(agent, "claude desktop"),
		strings.Contains(agent, "claude/") && strings.Contains(agent, "electron/"):
		return "Claude Code"
	}
	return ""
}

// RememberIngressIdentity projects IDs before any gateway rewrite.
func RememberIngressIdentity(req *http.Request, keyID, groupID int64, body []byte) *http.Request {
	return rememberIdentity(req, keyID, groupID, body, false)
}

// RememberWebSocketIdentity captures the actual upgrade headers and first client frame.
func RememberWebSocketIdentity(req *http.Request, keyID, groupID int64, body []byte) *http.Request {
	return rememberIdentity(req, keyID, groupID, body, true)
}

func rememberIdentity(req *http.Request, keyID, groupID int64, body []byte, ws bool) *http.Request {
	app := identityApplication(req.UserAgent())
	path := req.URL.Path
	legacy := identityKeyID > 0 && keyID == identityKeyID && strings.HasSuffix(path, "/messages")
	modelProtocol := ws || strings.HasSuffix(path, "/messages") || strings.HasSuffix(path, "/responses") || strings.HasSuffix(path, "/responses/compact")
	if keyID <= 0 || (!legacy && !(identityAllKeys && (app != "" || modelProtocol))) {
		return req
	}
	ctx := req.Context()
	gatewayID, _ := ctx.Value(ctxkey.RequestID).(string)
	clientID, _ := ctx.Value(ctxkey.ClientRequestID).(string)
	if gatewayID == "" && clientID == "" {
		return req
	}
	scope := &identityScope{keyID: keyID, groupID: groupID, gatewayID: gatewayID, clientID: clientID,
		app: app, inboundPath: req.URL.EscapedPath(), ws: ws}
	scope.turn.Store(&identityTurn{number: 1, snapshot: readIdentity(req.Header, body, true)})
	return req.WithContext(context.WithValue(ctx, identityScopeKey{}, scope))
}

// AdvanceWebSocketIdentity observes the next accepted client response.create
// before normalization. The same turn is retained across transport retries.
func AdvanceWebSocketIdentity(ctx context.Context, body []byte) {
	scope, _ := ctx.Value(identityScopeKey{}).(*identityScope)
	if scope == nil || !scope.ws {
		return
	}
	previous := scope.turn.Load()
	scope.turn.Store(&identityTurn{number: previous.number + 1, snapshot: identitySnapshot{
		Header: previous.snapshot.Header,
		Body:   snapshotIdentityBody(body, ""),
	}})
}

// WithIdentityUsageTurn freezes the turn before asynchronous usage recording.
func WithIdentityUsageTurn(ctx context.Context) context.Context {
	scope, _ := ctx.Value(identityScopeKey{}).(*identityScope)
	if scope == nil || !scope.ws {
		return ctx
	}
	return context.WithValue(ctx, usageIdentityTurnKey{}, scope.turn.Load().number)
}

// LogIdentityUsageLink records the exact billing ID so later turns on the same
// WebSocket upgrade can be joined without using timing or the Session ID.
func LogIdentityUsageLink(ctx context.Context, accountID int64, usageRequestID string) {
	scope, _ := ctx.Value(identityScopeKey{}).(*identityScope)
	turn, ok := ctx.Value(usageIdentityTurnKey{}).(uint64)
	if scope == nil || !ok || usageRequestID == "" || identityValueReason(usageRequestID) != "" {
		return
	}
	logger.L().Info("egress_identity_usage_link", zap.String("request_id", scope.gatewayID),
		zap.String("client_request_id", scope.clientID), zap.Int64("api_key_id", scope.keyID),
		zap.Int64("group_id", scope.groupID), zap.Int64("account_id", accountID),
		zap.Uint64("turn", turn), zap.String("usage_request_id", usageRequestID))
}

func IdentityEnabled(ctx context.Context) bool {
	_, ok := ctx.Value(identityScopeKey{}).(*identityScope)
	return ok
}

// SnapshotIdentityHeaders retains only allowlisted fields, including on pooled connections.
func SnapshotIdentityHeaders(headers http.Header) IdentityHeaders {
	return readIdentityHeaders(headers, identityHeaders)
}

// TraceIdentityHTTP observes the final outbound request and the transport that sends it.
func TraceIdentityHTTP(req *http.Request, accountID int64, proxyURL string, plugin bool) (*http.Request, func(*http.Response, error)) {
	if req == nil || req.URL == nil || accountID <= 0 || !IdentityEnabled(req.Context()) {
		return req, nil
	}
	body, reason := readIdentityBody(req)
	outbound := identitySnapshot{Header: SnapshotIdentityHeaders(req.Header), Body: snapshotIdentityBody(body, reason)}
	attempt := beginIdentityAttempt(req.Context(), accountID, req.Method, req.URL, outbound)
	var trace *RouteTrace
	if !plugin {
		ctx, routeTrace := TraceNetworkRoute(req.Context(), req.URL.String(), proxyURL, false)
		trace = routeTrace
		req = req.WithContext(ctx)
	}
	return req, func(resp *http.Response, err error) {
		attempt.route = trace.Snapshot()
		if plugin {
			attempt.route = NetworkRoute{Kind: "plugin", Evidence: "plugin_exit_unobserved"}
		}
		if trace != nil && trace.wrote.Load() {
			attempt.MarkWritten()
		}
		if resp != nil {
			if final := resp.Request; !plugin && final != nil && final.URL != nil &&
				(final.Method != req.Method || final.URL.String() != req.URL.String()) {
				finalBody, finalReason := readIdentityBody(final)
				attempt.method, attempt.target = final.Method, final.URL
				attempt.outbound = identitySnapshot{Header: SnapshotIdentityHeaders(final.Header), Body: snapshotIdentityBody(finalBody, finalReason)}
			}
			attempt.status = resp.StatusCode
			attempt.headers = readIdentityHeaders(resp.Header, identityProviderHeaders)
			attempt.MarkWritten()
		}
		attempt.Finish(err)
	}
}

// IdentityAttempt retains ID projections for a single upstream transport attempt.
type IdentityAttempt struct {
	fields     []zap.Field
	event      string
	status     int
	headers    IdentityHeaders
	responseID identityValue
	requestIDs map[string]identityValue
	route      NetworkRoute
	wrote      atomic.Bool
	phase      string
	method     string
	target     *url.URL
	outbound   identitySnapshot
	once       sync.Once
}

func beginIdentityAttempt(ctx context.Context, accountID int64, method string, target *url.URL, outbound identitySnapshot) *IdentityAttempt {
	scope, _ := ctx.Value(identityScopeKey{}).(*identityScope)
	turn := scope.turn.Load()
	ingressTransport := "http"
	if scope.ws {
		ingressTransport = "websocket"
	}
	return &IdentityAttempt{event: "egress_identity_http_attempt", phase: "request", method: method, target: target, outbound: outbound, fields: []zap.Field{
		zap.Int("identity_schema", 3), zap.String("request_id", scope.gatewayID), zap.String("client_request_id", scope.clientID),
		zap.Int64("api_key_id", scope.keyID), zap.Int64("group_id", scope.groupID), zap.Int64("account_id", accountID),
		zap.String("application", scope.app), zap.String("inbound_path", scope.inboundPath),
		zap.String("ingress_transport", ingressTransport), zap.Uint64("turn", turn.number),
		zap.Uint64("attempt", scope.attempts.Add(1)), zap.Time("sent_at", time.Now()),
		zap.Any("ingress", turn.snapshot),
	}}
}

// StartIdentityWebSocket captures the actual dial headers and the final response.create frame.
func StartIdentityWebSocket(ctx context.Context, accountID int64, target string, headers IdentityHeaders, handshake http.Header, request []byte, route NetworkRoute) *IdentityAttempt {
	attempt := beginIdentityWebSocket(ctx, accountID, target, headers, request, "")
	if attempt != nil {
		attempt.status = http.StatusSwitchingProtocols
		attempt.headers = readIdentityHeaders(handshake, identityProviderHeaders)
		attempt.route = route
	}
	return attempt
}

func beginIdentityWebSocket(ctx context.Context, accountID int64, target string, headers IdentityHeaders, body []byte, bodyReason string) *IdentityAttempt {
	if !IdentityEnabled(ctx) {
		return nil
	}
	parsed, err := url.Parse(target)
	if err != nil {
		return nil
	}
	outbound := identitySnapshot{Header: headers, Body: snapshotIdentityBody(body, bodyReason)}
	attempt := beginIdentityAttempt(ctx, accountID, "WEBSOCKET", parsed, outbound)
	attempt.event = "egress_identity_ws_attempt"
	return attempt
}

// LogIdentityWebSocketDialFailure retains handshake evidence separately from a model frame.
func LogIdentityWebSocketDialFailure(ctx context.Context, accountID int64, target string, headers, response http.Header, status int, trace *RouteTrace, err error) {
	if !IdentityEnabled(ctx) {
		return
	}
	attempt := beginIdentityWebSocket(ctx, accountID, target, SnapshotIdentityHeaders(headers), nil, "frame_not_written")
	if attempt == nil {
		return
	}
	attempt.phase = "handshake"
	attempt.status = status
	attempt.headers = readIdentityHeaders(response, identityProviderHeaders)
	attempt.route = trace.Snapshot()
	if status != 0 || (trace != nil && trace.wrote.Load()) {
		attempt.MarkWritten()
	}
	attempt.Finish(err)
}

func (a *IdentityAttempt) MarkWritten() {
	if a != nil {
		a.wrote.Store(true)
	}
}

func (a *IdentityAttempt) ObserveFrame(frame []byte) {
	if a == nil {
		return
	}
	switch gjson.GetBytes(frame, "type").String() {
	case "response.created", "response.completed", "response.done", "response.failed", "response.incomplete", "response.cancelled", "error":
		a.MarkWritten()
	default:
		return
	}
	for _, path := range []string{"response.id", "response_id", "request_id", "response.request_id", "error.request_id"} {
		value := identityJSON(gjson.GetBytes(frame, path), "")
		if len(value.Values) == 0 {
			continue
		}
		if path == "response.id" || path == "response_id" {
			a.responseID = value
		} else {
			if a.requestIDs == nil {
				a.requestIDs = make(map[string]identityValue)
			}
			a.requestIDs[path] = value
		}
	}
}

func (a *IdentityAttempt) Finish(err error) {
	if a == nil {
		return
	}
	a.once.Do(func() {
		a.fields = append(a.fields, zap.String("method", a.method), zap.String("host", a.target.Hostname()),
			zap.String("path", a.target.EscapedPath()), zap.Any("egress", a.outbound))
		a.fields = append(a.fields, zap.Any("egress_route", a.route), zap.String("phase", a.phase), zap.Bool("write_confirmed", a.wrote.Load()))
		if a.status != 0 {
			a.fields = append(a.fields, zap.Int("upstream_status", a.status), zap.Any("upstream_response_request_ids", a.headers))
		}
		if len(a.responseID.Values) > 0 {
			a.fields = append(a.fields, zap.String("upstream_response_id", a.responseID.Values[0]))
		}
		if len(a.requestIDs) > 0 {
			a.fields = append(a.fields, zap.Any("upstream_frame_request_ids", a.requestIDs))
		}
		if err != nil {
			a.fields = append(a.fields, zap.String("transport_error_type", fmt.Sprintf("%T", err)))
		}
		logger.L().Info(a.event, a.fields...)
	})
}

func readIdentityBody(req *http.Request) ([]byte, string) {
	if req.Body == nil || req.Body == http.NoBody {
		return nil, ""
	}
	if req.GetBody == nil {
		return nil, "body_not_replayable"
	}
	body, err := req.GetBody()
	if err != nil {
		return nil, "body_open_error"
	}
	defer body.Close()
	if req.ContentLength > 0 {
		data := make([]byte, req.ContentLength)
		if _, err = io.ReadFull(body, data); err != nil {
			return nil, "body_read_error"
		}
		return data, ""
	}
	raw, err := io.ReadAll(body)
	if err != nil {
		return nil, "body_read_error"
	}
	return raw, ""
}

func readIdentity(headers http.Header, body []byte, observed bool) identitySnapshot {
	reason := ""
	if !observed {
		reason = "body_unavailable"
	}
	return identitySnapshot{Header: SnapshotIdentityHeaders(headers), Body: snapshotIdentityBody(body, reason)}
}

func snapshotIdentityBody(body []byte, reason string) map[string]identityValue {
	var root gjson.Result
	if reason == "" && len(body) != 0 {
		if gjson.ValidBytes(body) {
			root = gjson.ParseBytes(body)
		} else {
			reason = "invalid_json"
		}
	}
	out := make(map[string]identityValue)
	projectIDs(out, "", root, reason)
	for _, name := range []string{"prompt_cache_key", "safety_identifier"} {
		out[name] = identityJSON(root.Get(name), reason)
	}
	for _, name := range []string{"metadata", "client_metadata"} {
		metadata := root.Get(name)
		projectIDs(out, name+".", jsonIdentityObject(metadata), reason)
		if name == "client_metadata" {
			projectIdentityObject(out, name+".x-codex-turn-metadata", jsonIdentityObject(metadata).Get("x-codex-turn-metadata"), reason)
		}
	}
	for _, name := range []string{"conversation", "thread", "session"} {
		value := root.Get(name)
		object := jsonIdentityObject(value)
		if object.IsObject() {
			value = object.Get("id")
		}
		out[name] = identityJSON(value, reason)
	}
	metadataUser := jsonIdentityObject(root.Get("metadata")).Get("user_id")
	projectIdentityObject(out, "metadata.user_id", metadataUser, reason)
	if reason == "" {
		if legacy := legacyMetadataIdentity.FindStringSubmatch(metadataUser.String()); legacy != nil {
			for i, name := range []string{"device_id", "account_uuid", "session_id"} {
				out["metadata.user_id."+name] = identityJSON(gjson.Result{Type: gjson.String, Str: legacy[i+1]}, "")
			}
		}
	}
	return out
}

func projectIDs(out map[string]identityValue, prefix string, root gjson.Result, reason string) {
	for _, name := range identityIDs {
		out[prefix+name] = identityJSON(root.Get(name), reason)
	}
}

func jsonIdentityObject(value gjson.Result) gjson.Result {
	if value.Type == gjson.String {
		parsed := gjson.Parse(value.Str)
		if parsed.IsObject() && gjson.Valid(value.Str) {
			return parsed
		}
		return gjson.Result{}
	}
	if value.IsObject() {
		return value
	}
	return gjson.Result{}
}

func projectIdentityObject(out map[string]identityValue, prefix string, value gjson.Result, reason string) {
	object := jsonIdentityObject(value)
	field := identityJSON(value, reason)
	nestedReason := reason
	if reason == "" && object.IsObject() {
		field = identityValue{State: "present", Reason: "structured_id_fields_logged"}
	} else if reason == "" && value.Exists() && value.Type != gjson.Null && value.String() != "" {
		nestedReason = "no_structured_id_fields"
	}
	out[prefix] = field
	projectIDs(out, prefix+".", object, nestedReason)
}

func readIdentityHeaders(headers http.Header, names []string) IdentityHeaders {
	out := make(IdentityHeaders, len(names))
	for _, name := range names {
		out[name] = identityValue{State: "absent"}
		if name == "x-codex-turn-metadata" {
			projectIDs(out, name+".", gjson.Result{}, "")
		}
	}
	for key, values := range headers {
		name := strings.ToLower(key)
		field, ok := out[name]
		if !ok {
			continue
		}
		field.State = "present"
		for _, value := range values {
			if name == "x-codex-turn-metadata" {
				structured := make(map[string]identityValue)
				projectIdentityObject(structured, name, gjson.Result{Type: gjson.String, Str: value}, "")
				for k, v := range structured {
					if k != name {
						if existing, exists := out[k]; exists && len(existing.Values) > 0 {
							v.Values = append(existing.Values, v.Values...)
							v.State = "present"
						}
						out[k] = v
					}
				}
				field.Reason = structured[name].Reason
				field.Values = append(field.Values, structured[name].Values...)
				continue
			}
			if reason := identityValueReason(value); reason == "" {
				field.Values = append(field.Values, strings.Clone(value))
			} else {
				field.Reason = reason
			}
		}
		out[name] = field
	}
	return out
}

func identityJSON(result gjson.Result, reason string) identityValue {
	if reason != "" {
		return identityValue{State: "unobserved", Reason: reason}
	}
	if !result.Exists() {
		return identityValue{State: "absent"}
	}
	field := identityValue{State: "present"}
	switch result.Type {
	case gjson.String, gjson.Number, gjson.True, gjson.False:
		value := result.String()
		field.Reason = identityValueReason(value)
		if field.Reason == "" {
			field.Values = []string{strings.Clone(value)}
		}
	case gjson.Null:
		field.Reason = "null"
	default:
		field.Reason = "unsupported_structure"
	}
	return field
}

func identityValueReason(value string) string {
	switch {
	case credentialIdentity.MatchString(value):
		return "credential_like"
	case len(value) > 4096:
		return "oversized_id"
	case !utf8.ValidString(value) || strings.IndexFunc(value, unicode.IsControl) >= 0:
		return "invalid_id_encoding"
	default:
		return ""
	}
}
