//go:build unit

package handler

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/pkg/tlsfingerprint"
	middleware "github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

type haikuWireAttempt struct {
	account      int64
	body         string
	path         string
	reservations []float64
}

type haikuMessagesTestUpstream struct {
	service.HTTPUpstream
	cache    *handlerInflightCache
	attempts []haikuWireAttempt
}

func (u *haikuMessagesTestUpstream) DoWithTLS(req *http.Request, _ string, account int64, _ int, _ *tlsfingerprint.Profile) (*http.Response, error) {
	body, err := io.ReadAll(req.Body)
	if err != nil {
		return nil, err
	}
	attempt := haikuWireAttempt{account: account, body: string(body), path: req.URL.Path}
	u.cache.mu.Lock()
	for _, reserved := range u.cache.res {
		attempt.reservations = append(attempt.reservations, reserved)
	}
	u.cache.mu.Unlock()
	u.attempts = append(u.attempts, attempt)

	// Invalid upstream JSON is a deterministic pre-content failover. Only the
	// second account returns a billable success with an observed model name.
	response := "temporarily unavailable"
	if account == 12 {
		response = `{"id":"msg_haiku","type":"message","role":"assistant","model":"provider-reported-snapshot","content":[{"type":"text","text":"OK"}],"usage":{"input_tokens":40,"output_tokens":20,"cache_creation_input_tokens":25,"cache_read_input_tokens":100,"cache_creation":{"ephemeral_5m_input_tokens":15,"ephemeral_1h_input_tokens":10}}}`
	}
	return &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": {"application/json"}, "X-Request-Id": {"haiku-fixture"}, "X-Amzn-Requestid": {"haiku-fixture"}}, Body: io.NopCloser(strings.NewReader(response))}, nil
}

func TestMessagesHaikuSubagentFailoverReservesAndBillsFinalWireModel(t *testing.T) {
	for _, provider := range []string{service.AccountTypeAPIKey, service.AccountTypeBedrock} {
		t.Run(provider, func(t *testing.T) { verifyHaikuFailoverBill(t, provider) })
	}
}

func verifyHaikuFailoverBill(t *testing.T, provider string) {
	gin.SetMode(gin.TestMode)
	const requested = "claude-opus-5-5"
	const newest = "claude-haiku-5-5"
	const older = "claude-haiku-4-5-20251001"
	billedModel := older
	group := &service.Group{ID: 42, Hydrated: true, Platform: service.PlatformAnthropic, Status: service.StatusActive, RateMultiplier: 1, ClaudeSubagentRoutingEnabled: true}
	rate := func(v float64) *float64 { return &v }
	group.ModelPricing = []service.ChannelModelPricing{
		{Models: []string{newest}, InputPrice: rate(1e-4), OutputPrice: rate(3e-4)},
		{Models: []string{older}, InputPrice: rate(1e-6), OutputPrice: rate(4e-6), CacheWritePrice: rate(2e-6), CacheWrite1hPrice: rate(3e-6), CacheReadPrice: rate(0.4e-6)},
	}
	account := func(id int64, priority int, mapping map[string]any) *service.Account {
		return &service.Account{ID: id, Platform: service.PlatformAnthropic, Type: service.AccountTypeAPIKey,
			Status: service.StatusActive, Schedulable: true, Priority: priority, Concurrency: 1,
			Credentials:   map[string]any{"api_key": "test-key", "model_mapping": mapping},
			AccountGroups: []service.AccountGroup{{AccountID: id, GroupID: group.ID}}}
	}
	accounts := []*service.Account{account(11, 1, map[string]any{older: older, newest: newest}), account(12, 2, map[string]any{older: older})}
	if provider == service.AccountTypeBedrock {
		accounts[1].Type = provider
		accounts[1].Credentials["auth_mode"] = "apikey"
		accounts[1].Credentials["aws_region"] = "eu-west-1"
		billedModel = "eu.anthropic.claude-haiku-4-5-20251001-v1:0"
	}
	cfg := &config.Config{}
	cfg.Default.RateMultiplier = 1
	cfg.Billing.InflightReservation = config.InflightReservationConfig{Enabled: true, TTLSeconds: 60}
	cache := newHandlerInflightCache(100)
	billingCache := service.NewBillingCacheService(cache, nil, nil, nil, nil, nil, cfg, nil)
	t.Cleanup(billingCache.Stop)
	upstream := &haikuMessagesTestUpstream{cache: cache}
	usageRepo := &openAIWSUsageHandlerUsageLogRepoStub{created: make(chan *service.UsageLog, 2)}
	billingRepo := &compatStreamUsageBillingRepo{}
	snapshot := service.NewSchedulerSnapshotService(&fakeSchedulerCache{accounts: accounts}, nil, nil, nil, nil)
	concurrency := service.NewConcurrencyService(&fakeConcurrencyCache{})
	prices := service.NewBillingService(cfg, nil)
	gw := service.NewGatewayService(nil, &fakeGroupRepo{group: group}, usageRepo, billingRepo, nil, nil, nil, nil, cfg,
		snapshot, concurrency, prices, service.NewRateLimitService(nil, nil, cfg, nil, nil), nil, nil, upstream, &service.DeferredService{}, nil, nil, nil, nil, nil, nil, nil, service.NewModelPricingResolver(nil, prices), nil, nil, nil)
	h := &GatewayHandler{gatewayService: gw, cfg: cfg, billingCacheService: billingCache, maxAccountSwitches: 2,
		concurrencyHelper: NewConcurrencyHelper(concurrency, SSEPingFormatClaude, 0)}
	user := &service.User{ID: 6, Balance: 100, Concurrency: 1}
	key := &service.APIKey{ID: 7, GroupID: &group.ID, Group: group, UserID: user.ID, User: user, Status: service.StatusActive}
	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/messages", strings.NewReader(`{"model":"claude-opus-5-5","max_tokens":100,"system":[{"type":"text","text":"x-anthropic-billing-header: cc_is_subagent=true; cc_prev_req=previous; cc_version=2.1.37.old; cch=opaque;"},{"type":"text","text":"Keep the invoice short."}],"fallbacks":["claude-opus-5-5"],"messages":[{"role":"user","content":"Summarize"}]}`))
	c.Request.Header.Set("Content-Type", "application/json")
	c.Set(string(middleware.ContextKeyAPIKey), key)
	c.Set(string(middleware.ContextKeyUser), middleware.AuthSubject{UserID: user.ID, Concurrency: 1})
	h.Messages(c)

	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	require.Len(t, upstream.attempts, 2)
	for i, want := range []string{newest, older} {
		sent := upstream.attempts[i]
		require.Equal(t, int64(11+i), sent.account)
		if provider == service.AccountTypeBedrock && i == 1 {
			require.Equal(t, "/model/"+billedModel+"/invoke", sent.path)
			require.False(t, gjson.Get(sent.body, "model").Exists())
		} else {
			require.Equal(t, want, gjson.Get(sent.body, "model").String())
		}
		require.False(t, gjson.Get(sent.body, "fallbacks").Exists())
		require.Len(t, gjson.Get(sent.body, "system").Array(), 2)
		require.Equal(t, "x-anthropic-billing-header: cc_is_subagent=true; cc_prev_req=previous; cc_version=2.1.37.d86; cch=e2683; cc_entrypoint=cli;", gjson.Get(sent.body, "system.0.text").String())
		require.Equal(t, "Keep the invoice short.", gjson.Get(sent.body, "system.1.text").String())
		require.Len(t, sent.reservations, 1, "only the current attempt may hold a reservation")
	}
	require.Greater(t, upstream.attempts[0].reservations[0], upstream.attempts[1].reservations[0]*10)
	require.Zero(t, cache.count())

	require.Len(t, usageRepo.created, 1)
	log := <-usageRepo.created
	require.Equal(t, requested, log.RequestedModel)
	require.Equal(t, billedModel, *log.UpstreamModel)
	require.Equal(t, "provider-reported-snapshot", *log.UpstreamResponseModel)
	require.True(t, *log.UpstreamModelMismatch)
	require.Equal(t, 40, log.InputTokens)
	require.Equal(t, 20, log.OutputTokens)
	require.Equal(t, 25, log.CacheCreationTokens)
	require.Equal(t, 100, log.CacheReadTokens)
	expected := 40*1e-6 + 20*4e-6 + 15*2e-6 + 10*3e-6 + 100*0.4e-6
	require.InDelta(t, expected, log.ActualCost, 1e-12)
	require.Len(t, billingRepo.commands, 1)
	require.InDelta(t, expected, billingRepo.commands[0].BalanceCost, 1e-12)
}
