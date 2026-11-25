package handler

import (
	"context"
	"errors"
	"net/http"
	"strconv"

	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/tidwall/gjson"
	"go.uber.org/zap"
)

type haikuSubagentRoute struct {
	allowed func(string) bool
	thread  bool
	binding service.HaikuThreadBinding
}

func (h *GatewayHandler) rejectHaikuThread(c *gin.Context, streamStarted bool) {
	h.handleStreamingAwareErrorWithCode(c, http.StatusConflict, "invalid_request_error", "thread_rebuild_required",
		"Cannot continue this thread on its original Haiku account and model. Replay the full conversation with thread.type=create.", streamStarted)
}

func haikuGroupEnabled(key *service.APIKey, path string) bool {
	return key != nil && key.Group != nil && key.GroupID != nil && key.Group.Platform == service.PlatformAnthropic &&
		key.Group.ClaudeSubagentRoutingEnabled && path == "/v1/messages"
}

func (h *GatewayHandler) haikuRoutingPlan(c *gin.Context, key *service.APIKey, body []byte, requested string) (*haikuSubagentRoute, bool) {
	if !haikuGroupEnabled(key, c.Request.URL.Path) {
		return nil, true
	}
	ctx := c.Request.Context()
	attribution := service.ObserveClaudeAttribution(body, c.GetHeader("User-Agent"))
	if attribution.Header != "" || attribution.UserAgentVersion != "" {
		requestLogger(c, "handler.gateway.messages").Info("gateway.claude_client_attribution",
			zap.Int64("group_id", *key.GroupID),
			zap.String("expected_cli_version", key.Group.ClaudeCodeVersion),
			zap.Any("client_reported", attribution))
	}
	marked := attribution.Subagent == "true"
	thread := gjson.GetBytes(body, "thread")
	// The Messages API normally omits system on continue. Only a binding
	// created by a previous routed turn can opt such a request back in.
	if !marked && (thread.Get("type").String() != "continue" || gjson.GetBytes(body, "system").Exists()) {
		return nil, true
	}
	if err := service.ValidateHaikuSubagentEnvelope(body); err != nil {
		h.errorResponse(c, http.StatusBadRequest, "invalid_request_error", err.Error())
		return nil, false
	}
	plan := &haikuSubagentRoute{thread: thread.Exists() && thread.Type != gjson.Null}
	if plan.thread {
		switch thread.Get("type").String() {
		case "create":
		case "continue":
			id := thread.Get("previous_message_id")
			binding, err := h.gatewayService.HaikuThreadBinding(ctx, *key.GroupID, key.ID, id.Str)
			if !marked && errors.Is(err, service.ErrHaikuThreadNotFound) {
				return nil, true
			}
			if err != nil {
				if errors.Is(err, service.ErrHaikuThreadNotFound) || errors.Is(err, service.ErrHaikuThreadUnverified) {
					h.rejectHaikuThread(c, false)
				} else {
					h.errorResponse(c, http.StatusServiceUnavailable, "api_error", "Thread lookup temporarily unavailable")
				}
				return nil, false
			}
			plan.binding = binding
		default:
			h.errorResponse(c, http.StatusBadRequest, "invalid_request_error", "Unsupported thread type")
			return nil, false
		}
	}

	var policy *service.CustomerWorkspacePolicy
	var keyPolicy *service.CustomerWorkspaceKeyPolicy
	if store := service.CustomerWorkspaceRepositoryFromContext(ctx); store != nil && key.User != nil && !key.User.IsAdmin() {
		var err error
		policy, keyPolicy, err = store.LoadCustomerWorkspace(ctx, key.UserID, key.ID)
		if err != nil {
			h.rejectBillingAdmission(c, service.ErrBillingServiceUnavailable, false)
			return nil, false
		}
	}
	plan.allowed = func(model string) bool {
		return key.Group.ModelAllowlist.Allows(model) && policy.Allows(model) && keyPolicy.Allows(model)
	}
	if !plan.allowed(requested) || h.gatewayService.HaikuSubagentInboundModelRestricted(ctx, key.GroupID, requested) {
		h.rejectBillingAdmission(c, service.ErrCustomerWorkspaceModel, false)
		return nil, false
	}
	if plan.binding.AccountID != 0 && !plan.allowed(plan.binding.Model) {
		h.rejectHaikuThread(c, false)
		return nil, false
	}
	return plan, true
}

func (h *GatewayHandler) reserveHaikuAttempt(ctx context.Context, key *service.APIKey, sub *service.UserSubscription, selection *service.AccountSelectionResult,
	requested, selected string, body []byte, attemptBytes int) (context.Context, func(), *service.HaikuAttemptPricing, error) {
	price, err := h.gatewayService.HaikuAttemptPricing(ctx, key, selection.Account, selected, selection.HaikuProviderModel)
	if err != nil {
		return ctx, nil, nil, err
	}
	quote := tokenInflightEstimate(requested, body)
	quote.WorkspaceModel = selected
	quote.BodyBytes = attemptBytes
	quote.HaikuPricing = price
	ctx, done, err := reserveInflightBalanceCtx(ctx, h.billingCacheService, h.gatewayService, key, sub, quote)
	return ctx, done, price, err
}

func (h *GatewayHandler) rejectBillingAdmission(c *gin.Context, err error, streamStarted bool) {
	status, code, message, retry := billingErrorDetails(err)
	if retry > 0 {
		c.Header("Retry-After", strconv.Itoa(retry))
	}
	h.handleStreamingAwareError(c, status, code, message, streamStarted)
}
