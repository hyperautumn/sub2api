package handler

import (
	"context"
	"errors"
	"log/slog"
	"time"

	pkgerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
	"github.com/Wei-Shaw/sub2api/internal/pkg/requestmodel"

	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/tidwall/gjson"
)

// inflightReservationEstimator 估算单请求在途预留金额（USD）；false 表示无法定价。
type inflightReservationEstimator interface {
	EstimateInflightReservation(ctx context.Context, apiKey *service.APIKey, req service.InflightEstimateRequest) (float64, bool)
}

// requestMaxOutputTokens 从请求体中提取输出 token 上限（兼容 Anthropic / OpenAI Chat / Responses / Gemini）。
func requestMaxOutputTokens(body []byte) int {
	for _, path := range []string{"max_tokens", "max_completion_tokens", "max_output_tokens", "generationConfig.maxOutputTokens", "generation_config.max_output_tokens"} {
		if v := gjson.GetBytes(body, path); v.Exists() && v.Type == gjson.Number && v.Int() > 0 {
			return int(v.Int())
		}
	}
	return 0
}

// tokenInflightEstimate 文本类请求的估算输入。
func tokenInflightEstimate(model string, body []byte) service.InflightEstimateRequest {
	return service.InflightEstimateRequest{
		Model:            model,
		WorkspacePayload: body, WorkspaceContentType: "application/json",
		BodyBytes: len(body),
		MaxTokens: requestMaxOutputTokens(body),
		Kind:      service.InflightEstimateToken,
	}
}

func inflightNoop() {}

// reserveInflightBalance 在 CheckBillingEligibility 之后为余额模式请求登记在途预留。
//
// 成功时把预留句柄挂到 c.Request 的 context 上：之后通过 submit*UsageRecordTask 提交的
// 计费任务会接管一个引用，直到余额缓存实际扣减后才释放。返回的 done 必须 defer 调用
// （停止续期并归还 handler 引用；没有提交计费任务时即刻释放）。
// 开关关闭、订阅模式、Redis 故障时返回 no-op（fail-open）；无法定价时默认 fail-open，
// 配置 fail_closed_on_unpriced=true 时返回 ErrBillingPriceUnavailable。
func reserveInflightBalance(
	c *gin.Context,
	billing *service.BillingCacheService,
	estimator inflightReservationEstimator,
	apiKey *service.APIKey,
	subscription *service.UserSubscription,
	req service.InflightEstimateRequest,
) (func(), error) {
	if c == nil || c.Request == nil {
		return inflightNoop, nil
	}
	ctx, done, err := reserveInflightBalanceCtx(c.Request.Context(), billing, estimator, apiKey, subscription, req)
	if err != nil {
		return inflightNoop, err
	}
	c.Request = c.Request.WithContext(ctx)
	return done, nil
}

// reserveInflightBalanceCtx 同 reserveInflightBalance，但返回携带预留句柄的新 context
// （供 WebSocket 等自管 context 的路径）。
func reserveInflightBalanceCtx(
	ctx context.Context,
	billing *service.BillingCacheService,
	estimator inflightReservationEstimator,
	apiKey *service.APIKey,
	subscription *service.UserSubscription,
	req service.InflightEstimateRequest,
) (context.Context, func(), error) {
	request, err := reserveCustomerWorkspace(ctx, estimator, apiKey, subscription, req)
	if err != nil {
		return ctx, inflightNoop, err
	}
	ctx = service.WithCustomerWorkspaceRequest(ctx, request)
	balanceCtx, balanceDone, err := reserveBalanceOnly(ctx, billing, estimator, apiKey, subscription, req)
	if err != nil {
		request.HandlerDone()
		return ctx, inflightNoop, err
	}
	return balanceCtx, func() {
		request.HandlerDone()
		balanceDone()
	}, nil
}

func reserveBalanceOnly(
	ctx context.Context,
	billing *service.BillingCacheService,
	estimator inflightReservationEstimator,
	apiKey *service.APIKey,
	subscription *service.UserSubscription,
	req service.InflightEstimateRequest,
) (context.Context, func(), error) {
	if billing == nil || estimator == nil || apiKey == nil || apiKey.User == nil || !billing.InflightReservationEnabled() {
		return ctx, inflightNoop, nil
	}
	if apiKey.Group != nil && apiKey.Group.IsSubscriptionType() && subscription != nil {
		return ctx, inflightNoop, nil
	}
	estimate, priced := estimator.EstimateInflightReservation(ctx, apiKey, req)
	if !priced && billing.InflightReservationFailClosedOnUnpriced() {
		return ctx, inflightNoop, service.ErrBillingPriceUnavailable
	}
	if estimate <= 0 {
		return ctx, inflightNoop, nil
	}
	res, err := billing.ReserveInflight(ctx, apiKey.User, apiKey.Group, subscription, estimate)
	if err != nil {
		return ctx, inflightNoop, err
	}
	if res == nil {
		return ctx, inflightNoop, nil
	}
	return service.WithInflightReservation(ctx, res), res.HandlerDone, nil
}

type workspaceModelResolver interface {
	CustomerWorkspaceBillingModel(context.Context, *service.APIKey, string) string
}

func reserveCustomerWorkspace(
	ctx context.Context,
	estimator inflightReservationEstimator,
	apiKey *service.APIKey,
	subscription *service.UserSubscription,
	req service.InflightEstimateRequest,
) (*service.CustomerWorkspaceRequest, error) {
	store := service.CustomerWorkspaceRepositoryFromContext(ctx)
	if store == nil || apiKey == nil || apiKey.User == nil || apiKey.User.IsAdmin() || req.Model == "" {
		return nil, nil
	}
	p, k, err := store.LoadCustomerWorkspace(ctx, apiKey.UserID, apiKey.ID)
	if err != nil {
		slog.Error("load customer workspace policy", "user_id", apiKey.UserID, "error", err)
		return nil, service.ErrBillingServiceUnavailable
	}
	if !p.RequiresAdmission() && !k.RequiresAdmission() {
		return nil, nil
	}

	public := req.Model
	if model, ok := service.RequestedPublicModelFromContext(ctx); ok {
		public = model
	}
	if !p.Allows(public) || !k.Allows(public) {
		return nil, service.ErrCustomerWorkspaceModel
	}
	if len(req.WorkspacePayload) != 0 {
		for _, candidate := range requestmodel.FromBodyCandidates("", req.WorkspaceContentType, req.WorkspacePayload) {
			if !p.Allows(candidate) || !k.Allows(candidate) ||
				service.CustomerWorkspaceModel(candidate) != service.CustomerWorkspaceModel(public) {
				return nil, service.ErrCustomerWorkspaceModel
			}
		}
	}
	model := req.Model
	if req.WorkspaceModel != "" {
		model = req.WorkspaceModel
	}
	if req.HaikuPricing != nil {
		// Customer entitlements and discounts use the public Haiku model, even
		// when the quoted provider SKU is a regional Bedrock profile or Vertex ID.
		if !p.Allows(model) || !k.Allows(model) {
			return nil, service.ErrCustomerWorkspaceModel
		}
	} else if resolver, ok := estimator.(workspaceModelResolver); ok {
		model = resolver.CustomerWorkspaceBillingModel(ctx, apiKey, model)
	}
	model = service.CustomerWorkspaceModel(model)
	scopes := service.CustomerWorkspaceScopes(apiKey.User, apiKey.ID, model, p, k)
	discount := p.DiscountFor(model)
	if subscription != nil {
		discount = nil
	}
	if len(scopes) == 0 {
		return service.NewCustomerWorkspaceRequest(store, 0, discount), nil
	}
	admission := service.CustomerWorkspaceAdmission{UserID: apiKey.UserID, KeyID: apiKey.ID, Model: model, Scopes: scopes}
	if req.Kind == service.InflightEstimateToken {
		maxOutput := req.MaxTokens
		if maxOutput <= 0 {
			maxOutput = 8192
		}
		// Input JSON bytes are conservative for ordinary text. The billing
		// recorder replaces the reservation with provider-reported usage.
		admission.Tokens = int64(req.BodyBytes) + int64(maxOutput)
	}
	for _, scope := range scopes {
		if scope.Limits.HasSpend() {
			if estimator == nil {
				return nil, service.ErrBillingServiceUnavailable
			}
			quote := req
			quote.Model = model
			cost, priced := estimator.EstimateInflightReservation(ctx, apiKey, quote)
			if !priced {
				return nil, service.ErrBillingServiceUnavailable
			}
			admission.Cost = service.QuantizeUsageBillingAmount(cost)
			break
		}
	}
	admitCtx, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	id, err := store.AdmitCustomerWorkspace(admitCtx, admission)
	if err != nil {
		var appErr *pkgerrors.ApplicationError
		if errors.As(err, &appErr) && appErr.Code == 429 {
			return nil, err
		}
		slog.Error("reserve customer workspace quota", "user_id", apiKey.UserID, "error", err)
		return nil, service.ErrBillingServiceUnavailable
	}
	return service.NewCustomerWorkspaceRequest(store, id, discount), nil
}

// grokMediaInflightEstimate 媒体生成请求的估算输入；状态/内容查询返回空模型（不预留：
// 查询会为已生成的媒体计费，不能因余额预留而拦截用户取回已付费结果）。
func grokMediaInflightEstimate(endpoint service.GrokMediaEndpoint, model string, info service.GrokMediaRequestInfo, body []byte) service.InflightEstimateRequest {
	if !endpoint.IsGenerationRequest() {
		return service.InflightEstimateRequest{}
	}
	switch endpoint {
	case service.GrokMediaEndpointImagesGenerations, service.GrokMediaEndpointImagesEdits:
		return service.InflightEstimateRequest{Model: model, BodyBytes: len(body), Kind: service.InflightEstimateImage, Units: info.N}
	default:
		return service.InflightEstimateRequest{
			Model:                model,
			BodyBytes:            len(body),
			Kind:                 service.InflightEstimateVideo,
			Units:                1,
			VideoResolution:      info.Resolution,
			VideoDurationSeconds: info.DurationSeconds,
		}
	}
}

// grokVoiceSTTBytesPerSecond STT 时长粗估（~128kbps 压缩音频）。
const grokVoiceSTTBytesPerSecond = 16000

// grokVoiceInflightEstimate 语音 HTTP 接口估算：TTS 按输入字符数（百万字符），STT 按音频字节粗估时长（小时）。
// 其他接口（custom-voices）无音频计量，返回的估算为 0（不预留）。
func grokVoiceInflightEstimate(endpoint string, body []byte) service.InflightEstimateRequest {
	req := service.InflightEstimateRequest{Model: endpoint, Kind: service.InflightEstimateAudio, AudioMode: endpoint}
	switch endpoint {
	case "tts":
		req.AudioUnits = float64(len([]rune(extractGrokTTSInputText(body)))) / 1e6
	case "stt":
		req.AudioUnits = float64(len(body)) / grokVoiceSTTBytesPerSecond / 3600
	}
	return req
}
