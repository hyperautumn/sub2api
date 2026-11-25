package service

import (
	"context"
	"strings"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/pkg/timezone"
)

// HaikuAttemptPricing pins the outbound ID and its token card from admission
// through asynchronous settlement. A retry on another account gets a fresh card.
type HaikuAttemptPricing struct {
	model    string
	resolver *ModelPricingResolver
	card     *ResolvedPricing
}

func (p *HaikuAttemptPricing) Model() string { return p.model }

// HaikuAttemptPricing requires an identifiable price for this concrete Messages
// model even when balance reservations are disabled or the group is free.
func (s *GatewayService) HaikuAttemptPricing(ctx context.Context, apiKey *APIKey, account *Account, selected, outboundModel string) (*HaikuAttemptPricing, error) {
	if s == nil || s.billingService == nil || apiKey == nil || account == nil || selected == "" || outboundModel == "" {
		return nil, ErrBillingPriceUnavailable
	}
	resolver := s.resolver
	if resolver == nil {
		resolver = NewModelPricingResolver(s.channelService, s.billingService)
	}
	var base *ModelPricing
	switch {
	case account.IsBedrock():
		base = s.billingService.haikuCloudPrice("bedrock", outboundModel)
	case account.Type == AccountTypeServiceAccount:
		base = s.billingService.haikuCloudPrice("vertex_ai", outboundModel)
	default:
		base = s.billingService.haikuVersionPrice(outboundModel)
	}
	input := PricingInput{Model: outboundModel, Group: apiKey.Group, GroupID: apiKey.GroupID}
	catalogPrice := func(string) (*ModelPricing, string) {
		return base, PricingSourceLiteLLM
	}
	card := resolver.resolve(ctx, input, catalogPrice)
	if selected != outboundModel && card.channelPricing == nil {
		// A configured customer tariff for this concrete public version also
		// applies to its cloud SKU. Catalog prices stay provider-specific.
		input.Model = selected
		card = resolver.resolve(ctx, input, catalogPrice)
	}
	if card.Mode != BillingModeToken || card.BasePricing == nil {
		return nil, ErrBillingPriceUnavailable
	}
	// With no catalog entry, every billed token category needs an operator
	// price. Explicit zero is a valid price (including free cache reads).
	if base == nil {
		configured := card.channelPricing
		if configured == nil || configured.InputPrice == nil || configured.OutputPrice == nil ||
			configured.CacheReadPrice == nil || configured.CacheWritePrice == nil {
			return nil, ErrBillingPriceUnavailable
		}
	}
	return &HaikuAttemptPricing{model: outboundModel, resolver: resolver, card: card}, nil
}

func (s *BillingService) haikuCloudPrice(provider, model string) *ModelPricing {
	catalog := s.pricingService
	if catalog == nil {
		return nil
	}
	name := strings.ToLower(model)
	catalog.mu.RLock()
	entry := catalog.pricingData[provider+"/"+name]
	if entry == nil {
		if bare := catalog.pricingData[name]; bare != nil && strings.EqualFold(bare.LiteLLMProvider, provider) {
			entry = bare
		}
	}
	catalog.mu.RUnlock()
	if entry == nil || entry.TokenPricingAbsent {
		return nil
	}
	return s.catalogTokenPrice(model, entry, timezone.Now())
}

func (s *BillingService) haikuVersionPrice(model string) *ModelPricing {
	name := strings.ToLower(model)
	version := name
	if sep := strings.LastIndexByte(name, '-'); sep >= 0 {
		if date := name[sep+1:]; len(date) == 8 && isNumeric(date) {
			version = name[:sep]
		}
	}
	// Prefer a snapshot-specific catalog card. Only the undated name of this
	// same version can supply its default; a sibling Haiku is never a fallback.
	if catalog := s.pricingService; catalog != nil {
		catalog.mu.RLock()
		entry := catalog.pricingData[name]
		if entry == nil {
			entry = catalog.pricingData[version]
		}
		catalog.mu.RUnlock()
		if entry != nil && !entry.TokenPricingAbsent {
			return s.catalogTokenPrice(model, entry, timezone.Now())
		}
	}
	if card := s.fallbackPrices[name]; card != nil {
		return card
	}
	return s.fallbackPrices[version]
}

func (p *HaikuAttemptPricing) tokenCost(ctx context.Context, billing *BillingService, group *Group, tokens UsageTokens, multiplier float64, at time.Time, tier, effort string) (*CostBreakdown, error) {
	return billing.CalculateCostUnified(CostInput{
		Ctx: ctx, Model: p.model, Group: group, Tokens: tokens, RequestCount: 1,
		RateMultiplier: multiplier, PricingAt: at, ServiceTier: tier, ReasoningEffort: effort,
		Resolver: p.resolver, Resolved: p.card,
	})
}
