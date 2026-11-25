package handler

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

type haikuPriorMessageCache struct {
	service.GatewayCache
}

func (haikuPriorMessageCache) GetHaikuThread(_ context.Context, group, key int64, id string) (service.HaikuThreadBinding, error) {
	if group == 1 && key == 2 {
		switch id {
		case "msg_known":
			return service.HaikuThreadBinding{AccountID: 3, Model: "claude-haiku-4-5"}, nil
		case "msg_conflicted":
			return service.HaikuThreadBinding{}, service.ErrHaikuThreadUnverified
		case "msg_cache_failure":
			return service.HaikuThreadBinding{}, errors.New("test cache unavailable")
		}
	}
	return service.HaikuThreadBinding{}, service.ErrHaikuThreadNotFound
}
func (haikuPriorMessageCache) SetHaikuThread(context.Context, int64, int64, string, service.HaikuThreadBinding) error {
	return nil
}

func TestHaikuMessagesThreadRouting(t *testing.T) {
	svc := service.NewGatewayService(nil, nil, nil, nil, nil, nil, nil, haikuPriorMessageCache{}, nil,
		nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil)
	h := GatewayHandler{gatewayService: svc}
	group := &service.Group{ID: 1, Platform: service.PlatformAnthropic, ClaudeSubagentRoutingEnabled: true}
	const marker = `,"system":[{"type":"text","text":"x-anthropic-billing-header: cc_is_subagent=true;"}]`
	for _, tc := range []struct {
		name, id, extra string
		key             int64
		status          int
		routed          bool
	}{
		{"native continue binds without system", "msg_known", "", 2, 200, true},
		{"marked continue binds", "msg_known", marker, 2, 200, true},
		{"unknown native continue retains legacy routing", "msg_legacy", "", 2, 200, false},
		{"explicit false retains legacy routing", "msg_known", `,"system":[{"type":"text","text":"x-anthropic-billing-header: cc_is_subagent=false;"}]`, 2, 200, false},
		{"unknown marked thread must replay", "msg_legacy", marker, 2, 409, false},
		{"another client key cannot use binding", "msg_known", marker, 4, 409, false},
		{"unverified model must replay even without system", "msg_conflicted", "", 2, 409, false},
		{"cache outage must not switch accounts", "msg_cache_failure", "", 2, 503, false},
		{"ambiguous model rejected before forwarding", "msg_known", marker + `,"model":"another"`, 2, 400, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rec := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(rec)
			c.Request = httptest.NewRequest(http.MethodPost, "/v1/messages", nil)
			key := &service.APIKey{ID: tc.key, GroupID: &group.ID, Group: group}
			body := []byte(`{"model":"claude-opus-5-5","thread":{"type":"continue","previous_message_id":"` + tc.id + `"}` + tc.extra + `}`)
			plan, ok := h.haikuRoutingPlan(c, key, body, "claude-opus-5-5")
			require.Equal(t, tc.status, rec.Code, rec.Body.String())
			require.Equal(t, tc.status == 200, ok)
			require.Equal(t, tc.routed, plan != nil)
			if tc.routed {
				require.Equal(t, int64(3), plan.binding.AccountID)
				require.Equal(t, "claude-haiku-4-5", plan.binding.Model)
			}
		})
	}
}
