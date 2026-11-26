//go:build unit

package service

import (
	"bytes"
	"context"
	"encoding/base64"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

func testHaikuAccount(id int64, priority int, models ...string) Account {
	mapping := make(map[string]any, len(models))
	for _, model := range models {
		mapping[model] = model
	}
	return Account{ID: id, Platform: PlatformAnthropic, Type: AccountTypeAPIKey, Status: StatusActive, Schedulable: true, Concurrency: 2, Priority: priority,
		Credentials: map[string]any{"api_key": "test-key", "model_mapping": mapping}, AccountGroups: []AccountGroup{{GroupID: 1}}}
}

func TestHaikuSubagentSelection(t *testing.T) {
	ctx := context.Background()
	groupID := int64(1)
	const newer = "claude-haiku-5-10-20260601"
	const earlier = "claude-haiku-4-5"
	oauth := testHaikuAccount(1, 1, newer)
	oauth.Type = AccountTypeOAuth
	unknown := testHaikuAccount(2, 1)
	load := testHaikuAccount(3, 2, "claude-haiku-5-9", newer, "claude-haiku-5-10-20260101", "claude-3-5-haiku-20241022", earlier)
	backup := testHaikuAccount(4, 3, earlier)
	db := &mockAccountRepoForPlatform{accounts: []Account{oauth, unknown, load, backup}, accountsByID: make(map[int64]*Account)}
	for i := range db.accounts {
		db.accountsByID[db.accounts[i].ID] = &db.accounts[i]
	}
	group := &Group{ID: groupID, Platform: PlatformAnthropic, Status: StatusActive, Hydrated: true, ClaudeSubagentRoutingEnabled: true}
	svc := &GatewayService{cfg: testConfig(), accountRepo: db, groupRepo: &mockGroupRepoForGateway{groups: map[int64]*Group{groupID: group}},
		cache: &mockGatewayCacheForPlatform{sessionBindings: map[string]int64{"child": oauth.ID}}}
	check := func(wantAccount int64, wantModel string, excluded map[int64]struct{}, pinnedID int64, pinnedModel string, allow func(string) bool) {
		t.Helper()
		selection, model, err := svc.SelectHaikuSubagentAccount(ctx, &groupID, "child", excluded, "", 1, pinnedID, pinnedModel, allow)
		if wantAccount == 0 {
			require.Error(t, err)
			require.Nil(t, selection)
			return
		}
		require.NoError(t, err)
		require.Equal(t, wantAccount, selection.Account.ID)
		require.Equal(t, wantModel, model)
		selection.ReleaseFunc()
	}
	check(load.ID, newer, nil, 0, "", nil)
	check(backup.ID, earlier, map[int64]struct{}{load.ID: {}}, 0, "", nil)
	check(load.ID, earlier, nil, load.ID, earlier, nil)
	check(0, "", nil, load.ID, "claude-opus-5-5", nil)
	check(0, "", nil, oauth.ID, newer, nil)
	check(load.ID, earlier, nil, 0, "", func(s string) bool { return s == earlier })
	check(0, "", nil, 0, "", func(string) bool { return false })
	group.ModelRoutingEnabled = true
	group.ModelRouting = map[string][]int64{"claude-haiku-*": {backup.ID}}
	check(backup.ID, earlier, nil, 0, "", nil)
	group.ModelRoutingEnabled = false
	// A child sticky binding from the explicit priority test remains valid.
	delete(svc.cache.(*mockGatewayCacheForPlatform).sessionBindings, "child")
	channel := Channel{ID: 9, Status: StatusActive, GroupIDs: []int64{groupID}, RestrictModels: true, BillingModelSource: BillingModelSourceChannelMapped,
		ModelPricing: []ChannelModelPricing{{Platform: PlatformAnthropic, Models: []string{"claude-opus-5-5", earlier}}}}
	svc.channelService = newTestChannelService(makeStandardRepo(channel, map[int64]string{groupID: PlatformAnthropic}))
	check(load.ID, earlier, nil, 0, "", nil)
	require.True(t, svc.HaikuSubagentInboundModelRestricted(ctx, &groupID, "unlisted-model"))
	require.False(t, svc.HaikuSubagentInboundModelRestricted(ctx, &groupID, "claude-opus-5-5"))
	group.ClaudeSubagentRoutingEnabled = false
	check(0, "", nil, 0, "", nil)
}

func TestHaikuSubagentRejectsWildcardAndContradictoryTargets(t *testing.T) {
	account := testHaikuAccount(2, 1)
	account.Credentials["model_mapping"] = map[string]any{
		"*": "claude-haiku-7-5", "haiku-alias": "claude-haiku-6-5", "claude-haiku-6-5": "claude-opus-6-5",
		"custom": "claude-haiku-5-5-latest",
	}
	require.Empty(t, (&haikuSelection{}).accountModel(context.Background(), &account))
}

func TestHaikuSubagentPrepareAndForward(t *testing.T) {
	model := "claude-haiku-4-5"
	account := testHaikuAccount(3, 1, model)
	account.Extra = map[string]any{"anthropic_passthrough": true}
	original := []byte(`{"model":"claude-opus-5-5","max_tokens":200,"fallbacks":["claude-opus-5-5"],"messages":[{"role":"user","content":"hello"}],"system":[{"type":"text","text":"x-anthropic-billing-header: cc_is_subagent=true; cch=opaque;\nkeep same block"},{"type":"text","text":"keep next block"}]}`)
	parsed, err := ParseGatewayRequest(NewRequestBodyRef(original), PlatformAnthropic)
	require.NoError(t, err)
	attempt, err := PrepareHaikuSubagentAttempt(parsed, &account, model, model)
	require.NoError(t, err)
	require.Equal(t, "claude-opus-5-5", parsed.Model)
	require.Equal(t, original, parsed.Body.Bytes())

	response := `{"id":"msg_test","type":"message","model":"response-alias","usage":{"input_tokens":5,"output_tokens":7,"cache_read_input_tokens":6,"cache_creation_input_tokens":10,"cache_creation":{"ephemeral_5m_input_tokens":4,"ephemeral_1h_input_tokens":6}}}`
	upstream := &anthropicHTTPUpstreamRecorder{resp: &http.Response{StatusCode: 200, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(response))}}
	svc := &GatewayService{cfg: testConfig(), httpUpstream: upstream, rateLimitService: &RateLimitService{}}
	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/messages", nil)
	c.Request.Header.Set("User-Agent", "claude-cli/test")
	c.Request.Header.Set("X-App", "cli")
	c.Request.Header.Set("X-Stainless-Lang", "js")
	c.Request.Header.Set("X-Claude-Code-Session-Id", "client-session")
	c.Request.Header.Set("Anthropic-Version", "2023-06-01")
	c.Request.Header.Set("Anthropic-Beta", "oauth-2025-04-20,message-threads-test,claude-code-20250219")
	result, err := svc.Forward(context.Background(), c, &account, attempt)
	require.NoError(t, err)
	require.Equal(t, model, gjson.GetBytes(upstream.lastBody, "model").Str)
	require.False(t, gjson.GetBytes(upstream.lastBody, "fallbacks").Exists())
	lines := strings.Split(gjson.GetBytes(upstream.lastBody, "system.0.text").Str, "\n")
	require.Len(t, lines, 2)
	require.Equal(t, "x-anthropic-billing-header: cc_is_subagent=true; cch=2cf24; cc_entrypoint=cli;", lines[0])
	require.Equal(t, "keep same block", lines[1])
	require.Equal(t, "keep next block", gjson.GetBytes(upstream.lastBody, "system.1.text").Str)
	require.NotContains(t, string(upstream.lastBody), "cch=opaque")
	require.Equal(t, "Sub2API", getHeaderRaw(upstream.lastReq.Header, "user-agent"))
	require.Equal(t, "message-threads-test", getHeaderRaw(upstream.lastReq.Header, "anthropic-beta"))
	require.Equal(t, "test-key", getHeaderRaw(upstream.lastReq.Header, "x-api-key"))
	for _, key := range []string{"x-app", "x-stainless-lang", "x-claude-code-session-id"} {
		require.Empty(t, getHeaderRaw(upstream.lastReq.Header, key))
	}
	require.Equal(t, model, result.UpstreamModel)
	require.Equal(t, "response-alias", result.UpstreamResponseModel)
	require.Equal(t, 6, result.Usage.CacheReadInputTokens)
	require.Equal(t, 4, result.Usage.CacheCreation5mTokens)
	require.Equal(t, 6, result.Usage.CacheCreation1hTokens)
}

func TestHaikuSubagentContinuationWithoutSystem(t *testing.T) {
	account := testHaikuAccount(1, 1, "claude-haiku-5-5")
	for _, raw := range []string{
		`{"model":"claude-haiku-5-5","thread":{"type":"continue","previous_message_id":"msg_previous"}}`,
		`{"model":"claude-haiku-5-5","system":[{"type":"text","text":"x-anthropic-billing-header: cc_is_subagent=true;"}],"thread":{"type":"continue","previous_message_id":"msg_previous"}}`,
	} {
		parsed, err := ParseGatewayRequest(NewRequestBodyRef([]byte(raw)), PlatformAnthropic)
		require.NoError(t, err)
		attempt, err := PrepareHaikuSubagentAttempt(parsed, &account, parsed.Model, parsed.Model)
		require.NoError(t, err)
		require.Equal(t, gjson.Get(raw, "system").Raw, gjson.GetBytes(attempt.Body.Bytes(), "system").Raw)
		require.Equal(t, "msg_previous", gjson.GetBytes(attempt.Body.Bytes(), "thread.previous_message_id").Str)
	}
}

func TestHaikuSubagentEnvelopeRejectsAmbiguousRoutingFields(t *testing.T) {
	for _, body := range []string{
		`{"model":"a","model":"b"}`, `{"model":"a","MODEL":"b"}`,
		`{"thread":{"type":"continue","previous_message_id":"a","previous_message_id":"b"}}`,
		`{"system":[{"type":"text","text":"one","text":"two"}]}`,
		`{"fallbacks":[],"Fallbacks":[]}`,
	} {
		require.Error(t, ValidateHaikuSubagentEnvelope([]byte(body)))
	}
	require.NoError(t, ValidateHaikuSubagentEnvelope([]byte(`{"model":"claude-haiku-4-5","messages":[{"content":"model"}],"system":[{"type":"text","text":"hello"}]}`)))
}

func TestHaikuSubagentStreamingUsesProviderReportedUsage(t *testing.T) {
	const model = "claude-haiku-4-5"
	account := testHaikuAccount(3, 1, model)
	parsed, err := ParseGatewayRequest(NewRequestBodyRef([]byte(`{"model":"claude-opus-5-5","stream":true,"max_tokens":64,"messages":[{"role":"user","content":"hello"}],"system":[{"type":"text","text":"x-anthropic-billing-header: cc_is_subagent=true;"}]}`)), PlatformAnthropic)
	require.NoError(t, err)
	parsed, err = PrepareHaikuSubagentAttempt(parsed, &account, model, model)
	require.NoError(t, err)
	frames := "event: message_start\ndata: " + `{"type":"message_start","message":{"id":"msg_test","model":"claude-haiku-4-5","usage":{"input_tokens":2,"cache_read_input_tokens":3,"cache_creation_input_tokens":4}}}` + "\n\n" +
		"event: message_delta\ndata: " + `{"type":"message_delta","usage":{"output_tokens":9}}` + "\n\n" +
		"event: message_stop\ndata: " + `{"type":"message_stop"}` + "\n\n"
	upstream := &anthropicHTTPUpstreamRecorder{resp: &http.Response{StatusCode: 200, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(frames))}}
	svc := &GatewayService{cfg: testConfig(), httpUpstream: upstream, rateLimitService: &RateLimitService{}}
	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/messages", nil)
	result, err := svc.Forward(context.Background(), c, &account, parsed)
	require.NoError(t, err)
	require.Equal(t, model, result.UpstreamModel)
	require.Equal(t, model, result.UpstreamResponseModel)
	require.Equal(t, 2, result.Usage.InputTokens)
	require.Equal(t, 9, result.Usage.OutputTokens)
	require.Equal(t, 3, result.Usage.CacheReadInputTokens)
	require.Equal(t, 4, result.Usage.CacheCreationInputTokens)
	require.Contains(t, rec.Body.String(), "msg_test")
	require.Equal(t, "x-anthropic-billing-header: cc_is_subagent=true; cch=2cf24; cc_entrypoint=cli;", gjson.GetBytes(upstream.lastBody, "system.0.text").Str)
}

func TestHaikuSubagentUnmarkedContentHash(t *testing.T) {
	for _, tc := range []struct {
		name, kind      string
		optIn, wantHash bool
	}{
		{"gateway key", AccountTypeAPIKey, true, true},
		{"gateway key passthrough", AccountTypeAPIKey, true, true},
		{"oauth account", AccountTypeOAuth, true, true},
		{"legacy group", AccountTypeAPIKey, false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			account := testHaikuAccount(3, 1, "claude-opus-5-5")
			account.Type = tc.kind
			if tc.name == "gateway key passthrough" {
				account.Extra = map[string]any{"anthropic_passthrough": true}
			}
			account.Credentials["access_token"] = "test-only-token"
			account.Credentials["scope"] = "user:inference"
			parsed, err := ParseGatewayRequest(NewRequestBodyRef([]byte(`{"model":"claude-opus-5-5","messages":[{"role":"user","content":"hello"}],"max_tokens":100,"system":[{"type":"text","text":"user instructions"}]}`)), PlatformAnthropic)
			require.NoError(t, err)
			parsed.PreserveClaudeClientAttribution = tc.optIn
			upstream := &anthropicHTTPUpstreamRecorder{resp: &http.Response{StatusCode: 200, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(`{"type":"message","id":"msg_test","model":"claude-opus-5-5","usage":{"input_tokens":3,"output_tokens":4}}`))}}
			svc := &GatewayService{cfg: testConfig(), httpUpstream: upstream, rateLimitService: &RateLimitService{}}
			c, _ := gin.CreateTestContext(httptest.NewRecorder())
			c.Request = httptest.NewRequest(http.MethodPost, "/v1/messages", nil)
			result, err := svc.Forward(context.Background(), c, &account, parsed)
			require.NoError(t, err)
			require.Equal(t, "claude-opus-5-5", result.UpstreamModel)
			system := gjson.GetBytes(upstream.lastBody, "system").Array()
			if tc.wantHash {
				require.Len(t, system, 2)
				require.Equal(t, "x-anthropic-billing-header: cc_entrypoint=cli; cch=2cf24;", system[0].Get("text").Str)
			} else {
				require.Len(t, system, 1)
				require.NotContains(t, string(upstream.lastBody), "cc_entrypoint")
			}
			require.Equal(t, "user instructions", system[len(system)-1].Get("text").Str)
			require.NotContains(t, string(upstream.lastBody), "cc_version")
			require.Empty(t, getHeaderRaw(upstream.lastReq.Header, "x-app"))
		})
	}
}

func TestHaikuSubagentProviderTransports(t *testing.T) {
	const publicModel = "claude-haiku-4-5-20251001"
	const bedrockModel = "eu.anthropic.claude-haiku-4-5-20251001-v1:0"
	const vertexModel = "claude-haiku-4-5@20251001"
	const response = `{"id":"msg_ok","type":"message","model":"provider-response","usage":{"input_tokens":3,"output_tokens":4,"cache_creation_input_tokens":6,"cache_creation":{"ephemeral_5m_input_tokens":2,"ephemeral_1h_input_tokens":4}}}`
	const incoming = `{"model":"claude-haiku-4-5-20251001","messages":[{"role":"user","content":"Hello"}],"system":[{"type":"text","text":"x-anthropic-billing-header: cc_is_subagent=true; cc_version=2.1.37.old; cch=opaque;"}],"max_tokens":100}`

	for _, tc := range []struct {
		name, kind, provider, auth string
		creds, extra               map[string]any
		native                     bool
	}{
		{"workspace bearer", AccountTypeOAuth, publicModel, "Bearer operator-token", map[string]any{"access_token": "operator-token", "scope": "workspace:developer"}, nil, true},
		{"inference bearer", AccountTypeSetupToken, publicModel, "Bearer operator-token", map[string]any{"access_token": "operator-token", "scope": "workspace:inference", "federation_rule_id": "rule-1"}, nil, true},
		{"private Messages bearer", AccountTypeSetupToken, publicModel, "Bearer relay-token", map[string]any{"access_token": "relay-token", "token_audience": "https://upstream.example"}, map[string]any{"custom_base_url_enabled": true, "custom_base_url": "https://upstream.example"}, true},
		{"Bedrock key", AccountTypeBedrock, bedrockModel, "Bearer aws-token", map[string]any{"auth_mode": "apikey", "api_key": "aws-token", "aws_region": "eu-west-1"}, nil, false},
		{"Bedrock SigV4", AccountTypeBedrock, bedrockModel, "AWS4-HMAC-SHA256 ", map[string]any{"aws_access_key_id": "fixture-id", "aws_secret_access_key": "fixture-secret", "aws_region": "eu-west-1"}, nil, false},
		{"Vertex", AccountTypeServiceAccount, vertexModel, "Bearer vertex-token", map[string]any{"service_account_json": map[string]any{"client_email": "fixture@example.invalid", "private_key": "fixture-unused", "project_id": "test-project"}}, nil, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			account := testHaikuAccount(3, 1)
			account.Type, account.Credentials, account.Extra = tc.kind, tc.creds, tc.extra
			account.Credentials["model_mapping"] = map[string]any{"customer-haiku": tc.provider}
			require.Equal(t, publicModel, (&haikuSelection{}).accountModel(context.Background(), &account))
			_, hostModel := (&haikuSelection{model: publicModel}).choose(context.Background(), &account)
			require.Equal(t, tc.provider, hostModel)
			if !tc.native {
				require.Empty(t, (&haikuSelection{}).accountModel(WithHaikuMessageThread(context.Background()), &account))
			}
			parsed, err := ParseGatewayRequest(NewRequestBodyRef([]byte(incoming)), PlatformAnthropic)
			require.NoError(t, err)
			attempt, err := PrepareHaikuSubagentAttempt(parsed, &account, publicModel, tc.provider)
			require.NoError(t, err)
			up := &anthropicHTTPUpstreamRecorder{resp: &http.Response{StatusCode: 200, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(response))}}
			svc := &GatewayService{cfg: testConfig(), httpUpstream: up, rateLimitService: &RateLimitService{}}
			svc.cfg.Security.URLAllowlist.Enabled = false
			if tc.kind == AccountTypeServiceAccount {
				key, err := parseVertexServiceAccountKey(&account)
				require.NoError(t, err)
				cache := newClaudeTokenCacheStub()
				cache.tokens[vertexServiceAccountCacheKey(&account, key)] = "vertex-token"
				svc.claudeTokenProvider = NewClaudeTokenProvider(nil, cache, nil)
			}
			c, _ := gin.CreateTestContext(httptest.NewRecorder())
			c.Request = httptest.NewRequest(http.MethodPost, "/v1/messages", nil)
			c.Request.Header.Set("Authorization", "Bearer caller-secret")
			c.Request.Header.Set("User-Agent", "claude-cli/test")
			c.Request.Header.Set("X-App", "cli")
			result, err := svc.Forward(context.Background(), c, &account, attempt)
			require.NoError(t, err)
			require.Equal(t, tc.provider, result.UpstreamModel)
			require.Equal(t, "provider-response", result.UpstreamResponseModel)
			require.Equal(t, 4, result.Usage.CacheCreation1hTokens)
			require.Equal(t, "x-anthropic-billing-header: cc_is_subagent=true; cc_version=2.1.37.a74; cch=185f8; cc_entrypoint=cli;", gjson.GetBytes(up.lastBody, "system.0.text").Str)
			if tc.native {
				require.Equal(t, strings.NewReplacer("cch=opaque;", "cch=185f8; cc_entrypoint=cli;", "cc_version=2.1.37.old;", "cc_version=2.1.37.a74;").Replace(incoming), string(up.lastBody))
				require.Equal(t, "Sub2API", getHeaderRaw(up.lastReq.Header, "user-agent"))
				if tc.name == "private Messages bearer" {
					require.Equal(t, "upstream.example", up.lastReq.URL.Host)
				}
			} else {
				require.Contains(t, up.lastReq.URL.Path, tc.provider)
				require.False(t, gjson.GetBytes(up.lastBody, "model").Exists())
			}
			require.Empty(t, getHeaderRaw(up.lastReq.Header, "x-app"))
			require.True(t, strings.HasPrefix(getHeaderRaw(up.lastReq.Header, "authorization"), tc.auth))
			require.NotContains(t, getHeaderRaw(up.lastReq.Header, "authorization"), "caller-secret")
		})
	}
}

func TestHaikuSubagentIssuerAndCapability(t *testing.T) {
	account := testHaikuAccount(1, 1)
	account.Type = AccountTypeOAuth
	account.Credentials["access_token"] = "provider-token"
	account.Credentials["scope"] = "user:inference"
	account.SetUpstreamModelMetadataSnapshot(UpstreamModelMetadataSnapshot{Models: map[string]UpstreamModelMetadata{"claude-haiku-5-5": {ID: "claude-haiku-5-5"}}})
	require.Empty(t, (&haikuSelection{}).accountModel(context.Background(), &account))
	account.Credentials["scope"] = "workspace:developer"
	require.Equal(t, "claude-haiku-5-5", (&haikuSelection{}).accountModel(context.Background(), &account))
	account.Credentials["connection_id"] = "customer-linked"
	require.False(t, haikuMessagesPrincipal(&account))
	delete(account.Credentials, "connection_id")
	account.Credentials["scope"] = "workspace:inference"
	require.False(t, haikuMessagesPrincipal(&account))
	account.Extra = map[string]any{"custom_base_url_enabled": true, "custom_base_url": "https://issuer.example/v1"}
	account.Credentials["token_audience"] = "https://not-issuer.example"
	require.False(t, haikuMessagesPrincipal(&account))
	account.Credentials["token_audience"] = "https://issuer.example"
	require.True(t, haikuMessagesPrincipal(&account))
	account.Credentials["access_token"] = "sk-ant-oat01-fixture"
	require.False(t, haikuMessagesPrincipal(&account))
}

func TestHaikuSubagentBedrockPartialStream(t *testing.T) {
	const model = "claude-haiku-4-5-20251001"
	const frame = `{"type":"message_start","message":{"id":"msg_partial","model":"provider-response","usage":{"input_tokens":3,"cache_read_input_tokens":11}}}`
	account := testHaikuAccount(3, 1, model)
	account.Type = AccountTypeBedrock
	account.Credentials["auth_mode"] = "apikey"
	parsed, err := ParseGatewayRequest(NewRequestBodyRef([]byte(`{"model":"claude-opus-5-5","stream":true,"max_tokens":64,"messages":[],"system":[{"type":"text","text":"x-anthropic-billing-header: cc_is_subagent=true;"}]}`)), PlatformAnthropic)
	require.NoError(t, err)
	attempt, err := PrepareHaikuSubagentAttempt(parsed, &account, model, "us.anthropic.claude-haiku-4-5-20251001-v1:0")
	require.NoError(t, err)
	chunk := makeBedrockTestFrame("chunk", []byte(`{"bytes":"`+base64.StdEncoding.EncodeToString([]byte(frame))+`"}`))
	up := &anthropicHTTPUpstreamRecorder{resp: &http.Response{StatusCode: 200, Header: http.Header{}, Body: io.NopCloser(bytes.NewReader(chunk))}}
	svc := &GatewayService{cfg: testConfig(), httpUpstream: up}
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/messages", nil)
	result, err := svc.Forward(context.Background(), c, &account, attempt)
	require.ErrorIs(t, err, io.ErrUnexpectedEOF)
	require.NotNil(t, result)
	require.Equal(t, "provider-response", result.UpstreamResponseModel)
	require.Equal(t, 11, result.Usage.CacheReadInputTokens)
	require.Contains(t, result.UpstreamModel, "anthropic.claude-haiku-4-5-20251001")
}

func TestHaikuSubagentSelectedProviderIsPinned(t *testing.T) {
	const model = "claude-haiku-4-5-20251001"
	const direct = "anthropic.claude-haiku-4-5-20251001-v1:0"
	const profile = "us.anthropic.claude-haiku-4-5-20251001-v1:0"
	groupID := int64(1)
	a := testHaikuAccount(1, 1)
	a.Type = AccountTypeBedrock
	a.Credentials["auth_mode"] = "apikey"
	a.Credentials["model_mapping"] = map[string]any{"direct": direct, "regional": profile}
	group := &Group{ID: groupID, Platform: PlatformAnthropic, Status: StatusActive, Hydrated: true, ClaudeSubagentRoutingEnabled: true}
	channel := Channel{ID: 5, Status: StatusActive, GroupIDs: []int64{groupID}, RestrictModels: true, BillingModelSource: BillingModelSourceUpstream,
		ModelPricing: []ChannelModelPricing{{Platform: PlatformAnthropic, Models: []string{direct}}}}
	svc := &GatewayService{cfg: testConfig(), groupRepo: &mockGroupRepoForGateway{groups: map[int64]*Group{groupID: group}},
		accountRepo:    &mockAccountRepoForPlatform{accounts: []Account{a}, accountsByID: map[int64]*Account{a.ID: &a}},
		cache:          &mockGatewayCacheForPlatform{sessionBindings: map[string]int64{}},
		channelService: newTestChannelService(makeStandardRepo(channel, map[int64]string{groupID: PlatformAnthropic}))}
	result, selected, err := svc.SelectHaikuSubagentAccount(context.Background(), &groupID, "child", nil, "", 1, 0, "", nil)
	require.NoError(t, err)
	defer result.ReleaseFunc()
	require.Equal(t, model, selected)
	require.Equal(t, direct, result.HaikuProviderModel)
	_, unrestricted := (&haikuSelection{}).choose(context.Background(), &a)
	require.Equal(t, profile, unrestricted)

	body := []byte(`{"model":"claude-opus-5-5","system":[{"type":"text","text":"x-anthropic-billing-header: cc_is_subagent=true;"}],"max_tokens":80,"messages":[]}`)
	parsed, err := ParseGatewayRequest(NewRequestBodyRef(body), PlatformAnthropic)
	require.NoError(t, err)
	attempt, err := PrepareHaikuSubagentAttempt(parsed, result.Account, selected, result.HaikuProviderModel)
	require.NoError(t, err)
	require.Equal(t, direct, attempt.haikuProviderModel)
	rec := &anthropicHTTPUpstreamRecorder{resp: &http.Response{StatusCode: 200, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(`{"type":"message","usage":{"input_tokens":2,"output_tokens":3}}`))}}
	svc.httpUpstream = rec
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/messages", nil)
	forward, err := svc.Forward(context.Background(), c, result.Account, attempt)
	require.NoError(t, err)
	require.Equal(t, direct, forward.UpstreamModel)
	require.Contains(t, rec.lastReq.URL.Path, "/model/"+direct+"/invoke")
}

func TestHaikuSubagentAttributionCheckedAfterWireTransforms(t *testing.T) {
	const model = "claude-haiku-5-5"
	const body = `{"model":"claude-haiku-5-5","max_tokens":64,"system":[{"type":"text","text":"x-anthropic-billing-header: cc_is_subagent=true; cch=opaque;"},{"type":"text","text":"keep me"}],"messages":[{"role":"user","content":"hi"}],"context_management":{"edits":[]}}`
	a := testHaikuAccount(1, 1, model)
	parsed, err := ParseGatewayRequest(NewRequestBodyRef([]byte(body)), PlatformAnthropic)
	require.NoError(t, err)
	attempt, err := PrepareHaikuSubagentAttempt(parsed, &a, model, model)
	require.NoError(t, err)
	require.Equal(t, []byte(body), attempt.Body.Bytes())
	up := &anthropicHTTPUpstreamRecorder{resp: &http.Response{StatusCode: 200, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(`{"type":"message","usage":{"input_tokens":1}}`))}}
	svc := &GatewayService{cfg: testConfig(), httpUpstream: up, rateLimitService: &RateLimitService{}}
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/messages", nil)
	_, err = svc.Forward(context.Background(), c, &a, attempt)
	require.NoError(t, err)
	require.False(t, gjson.GetBytes(up.lastBody, "context_management").Exists())
	require.Equal(t, "x-anthropic-billing-header: cc_is_subagent=true; cch=8f434; cc_entrypoint=cli;", gjson.GetBytes(up.lastBody, "system.0.text").Str)
	require.Equal(t, "keep me", gjson.GetBytes(up.lastBody, "system.1.text").Str)
}
