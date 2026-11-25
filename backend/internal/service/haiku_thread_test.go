package service

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestHaikuMarkerReadsOnlyUnambiguousAttribution(t *testing.T) {
	const marker = claudeBillingHeaderPrefix + " cc_entrypoint=cli; cc_is_subagent=true;"
	for _, tc := range []struct {
		text string
		want bool
	}{
		{marker, true},
		{"before\n" + marker + "\nafter", true},
		{"please use " + marker, false},
		{claudeBillingHeaderPrefix + " cc_is_subagent=false;", false},
		{marker + " cc_is_subagent=false;", false},
		{marker + "\n" + marker, false},
		{"cc_is_subagent=true", false},
	} {
		block := map[string]string{"type": "text", "text": tc.text}
		body, _ := json.Marshal(map[string]any{"system": []any{block}})
		require.Equal(t, tc.want, ObserveClaudeAttribution(body, "").Subagent == "true", tc.text)
	}
	block := map[string]string{"type": "text", "text": marker}
	for _, body := range []any{
		map[string]any{"system": marker},
		map[string]any{"system": map[string]any{"0": block}},
		map[string]any{"system": []any{map[string]string{"type": "text", "text": "first"}, block}},
		map[string]any{"messages": []any{block}},
	} {
		raw, _ := json.Marshal(body)
		require.False(t, ObserveClaudeAttribution(raw, "").Subagent == "true")
	}
}

type recordingHaikuCache struct {
	GatewayCache
	group, key int64
	id         string
	binding    HaikuThreadBinding
}

func (r *recordingHaikuCache) SetHaikuThread(_ context.Context, group, key int64, id string, b HaikuThreadBinding) error {
	r.group, r.key, r.id, r.binding = group, key, id, b
	return nil
}

func (r *recordingHaikuCache) GetHaikuThread(_ context.Context, group, key int64, id string) (HaikuThreadBinding, error) {
	if group == r.group && key == r.key && id == r.id {
		if r.binding.AccountID == 0 {
			return HaikuThreadBinding{}, ErrHaikuThreadUnverified
		}
		return r.binding, nil
	}
	return HaikuThreadBinding{}, ErrHaikuThreadNotFound
}

func TestHaikuThreadTracksRawMessageBeforeJSONAndSSERewrites(t *testing.T) {
	const model = "claude-haiku-4-5"
	for _, payload := range []string{
		`{"type":"message","id":"msg_1","model":"claude-haiku-4-5"}`,
		`{"type":"message_start","message":{"id":"msg_1","model":"claude-haiku-4-5-20250929"}}`,
	} {
		ctx, _ := gin.CreateTestContext(httptest.NewRecorder())
		ctx.Request = httptest.NewRequest("POST", "/v1/messages", nil)
		s := GatewayService{cache: &recordingHaikuCache{}}
		s.TrackHaikuThread(ctx, 8, 9, 10, model)
		beginUpstreamResponseModelObservation(ctx).ObserveAnthropic([]byte(payload))
		b, err := s.HaikuThreadBinding(ctx.Request.Context(), 8, 9, "msg_1")
		require.NoError(t, err)
		require.Equal(t, HaikuThreadBinding{AccountID: 10, Model: model}, b)
		_, err = s.HaikuThreadBinding(ctx.Request.Context(), 8, 11, "msg_1")
		require.ErrorIs(t, err, ErrHaikuThreadNotFound)
	}
}

func TestHaikuThreadDoesNotBindConflictingResponseModel(t *testing.T) {
	ctx, _ := gin.CreateTestContext(httptest.NewRecorder())
	ctx.Request = httptest.NewRequest("POST", "/v1/messages", nil)
	s := GatewayService{cache: &recordingHaikuCache{}}
	s.TrackHaikuThread(ctx, 8, 9, 10, "claude-haiku-4-5")
	beginUpstreamResponseModelObservation(ctx).ObserveAnthropic([]byte(`{"type":"message","model":"claude-opus-4-5","id":"msg_2"}`))
	_, err := s.HaikuThreadBinding(ctx.Request.Context(), 8, 9, "msg_2")
	require.ErrorIs(t, err, ErrHaikuThreadUnverified)
}
