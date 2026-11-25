//go:build unit

package service

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestHaikuAttemptPricingRequiresActualVersion(t *testing.T) {
	svc := newInflightEstimateGateway(t, nil)
	key := &APIKey{User: &User{ID: 1}, Group: &Group{Platform: PlatformAnthropic, RateMultiplier: 1}}
	// Generic billing knows a family fallback for this spelling. It must not
	// authorize sending a child request or invent a cache price.
	name := "claude-haiku-99-1"
	account := testHaikuAccount(1, 1, name)
	_, err := svc.billingService.GetModelPricing(name)
	require.NoError(t, err)
	_, err = svc.HaikuAttemptPricing(context.Background(), key, &account, name, name)
	require.ErrorIs(t, err, ErrBillingPriceUnavailable)

	free := 0.0
	key.Group.ModelPricing = []ChannelModelPricing{{Models: []string{name}, BillingMode: BillingModeToken, InputPrice: &free, OutputPrice: &free}}
	_, err = svc.HaikuAttemptPricing(context.Background(), key, &account, name, name)
	require.ErrorIs(t, err, ErrBillingPriceUnavailable)
	key.Group.ModelPricing[0].CacheWritePrice = &free
	key.Group.ModelPricing[0].CacheReadPrice = &free
	price, err := svc.HaikuAttemptPricing(context.Background(), key, &account, name, name)
	require.NoError(t, err)
	cost, ok := svc.EstimateInflightReservation(context.Background(), key, InflightEstimateRequest{Model: name, HaikuPricing: price, MaxTokens: 50})
	require.True(t, ok)
	require.Zero(t, cost)
}

func TestHaikuAttemptPricingPinsEachTryAndAllUsage(t *testing.T) {
	const requested = "claude-opus-5-5"
	const newest = "claude-haiku-5-5"
	const retried = "claude-haiku-4-5-20251001"
	account := testHaikuAccount(5, 1, newest, retried)
	for _, source := range []string{BillingModelSourceRequested, BillingModelSourceChannelMapped, BillingModelSourceResponse} {
		t.Run(source, func(t *testing.T) {
			ctx := context.Background()
			usageRepo := &openAIRecordUsageLogRepoStub{inserted: true}
			userRepo := &openAIRecordUsageUserRepoStub{}
			svc := newGatewayRecordUsageServiceForTest(usageRepo, userRepo, &openAIRecordUsageSubRepoStub{})
			catalog := &PricingService{pricingData: map[string]*LiteLLMModelPricing{
				newest:                       {InputCostPerToken: 10e-6, OutputCostPerToken: 30e-6},
				"claude-haiku-4-5":           {InputCostPerToken: 9e-6, OutputCostPerToken: 20e-6},
				retried:                      {InputCostPerToken: 1e-6, OutputCostPerToken: 4e-6, CacheReadInputTokenCost: 0.4e-6, CacheCreationInputTokenCost: 1.5e-6, CacheCreationInputTokenCostAbove1hr: 3e-6},
				"other-upstream-declaration": {InputCostPerToken: 1e-10, OutputCostPerToken: 1e-10},
			}}
			svc.billingService.pricingService = catalog
			group := &Group{ID: 1, Platform: PlatformAnthropic, RateMultiplier: 1}
			user := &User{ID: 7}
			key := &APIKey{ID: 2, User: user, GroupID: &group.ID, Group: group}
			quote := InflightEstimateRequest{Model: requested, MaxTokens: 100, BodyBytes: 400}

			price, err := svc.HaikuAttemptPricing(ctx, key, &account, newest, newest)
			require.NoError(t, err)
			quote.HaikuPricing = price
			first, ok := svc.EstimateInflightReservation(ctx, key, quote)
			require.True(t, ok)
			require.InDelta(t, 0.004, first, 1e-12)
			price, err = svc.HaikuAttemptPricing(ctx, key, &account, retried, retried)
			require.NoError(t, err)
			quote.HaikuPricing = price
			second, ok := svc.EstimateInflightReservation(ctx, key, quote)
			require.True(t, ok)
			require.InDelta(t, 0.0005, second, 1e-12)

			// Simulate an operator refreshing the catalog before asynchronous billing.
			delete(catalog.pricingData, retried)
			input := &RecordUsageInput{
				Result: &ForwardResult{RequestID: "haiku-test", Model: requested, UpstreamModel: retried,
					HaikuPricing: price, UpstreamResponseModel: "other-upstream-declaration",
					Usage: ClaudeUsage{InputTokens: 100, OutputTokens: 20, CacheCreationInputTokens: 80, CacheReadInputTokens: 1000, CacheCreation5mTokens: 60, CacheCreation1hTokens: 20}},
				User: user, APIKey: key, Account: &Account{ID: 5, Platform: PlatformAnthropic}, ForceCacheBilling: true,
				ChannelUsageFields: ChannelUsageFields{OriginalModel: requested, ChannelMappedModel: requested, BillingModelSource: source},
			}
			require.NoError(t, svc.RecordUsage(ctx, input))
			log := usageRepo.lastLog
			require.NotNil(t, log)
			require.Equal(t, requested, log.RequestedModel)
			require.Equal(t, retried, *log.UpstreamModel)
			require.Equal(t, "other-upstream-declaration", *log.UpstreamResponseModel)
			require.True(t, *log.UpstreamModelMismatch)
			require.Equal(t, 1000, log.CacheReadTokens)
			require.Equal(t, 100, log.InputTokens)
			expected := 100*1e-6 + 20*4e-6 + 60*1.5e-6 + 20*3e-6 + 1000*0.4e-6
			require.InDelta(t, expected, log.ActualCost, 1e-12)
			require.InDelta(t, expected, userRepo.lastAmount, 1e-12)
			require.Equal(t, 1, userRepo.deductCalls)
		})
	}
}

func TestHaikuAttemptPricingUsesBedrockSKU(t *testing.T) {
	const public = "claude-haiku-4-5-20251001"
	const sku = "eu.anthropic.claude-haiku-4-5-20251001-v1:0"
	account := testHaikuAccount(5, 1, public)
	account.Type = AccountTypeBedrock
	account.Credentials["auth_mode"] = "apikey"
	account.Credentials["aws_region"] = "eu-west-1"
	svc := newInflightEstimateGateway(t, nil)
	group := &Group{Platform: PlatformAnthropic, RateMultiplier: 1}
	key := &APIKey{Group: group}
	ctx := context.Background()

	// Neither the Anthropic list price nor a price from a different AWS region
	// is an identified price for this account's actual inference profile.
	svc.billingService.pricingService = &PricingService{pricingData: map[string]*LiteLLMModelPricing{
		public: {LiteLLMProvider: "anthropic", InputCostPerToken: .99},
		"bedrock/us.anthropic.claude-haiku-4-5-20251001-v1:0": {InputCostPerToken: .88},
	}}
	_, err := svc.HaikuAttemptPricing(ctx, key, &account, public, sku)
	require.ErrorIs(t, err, ErrBillingPriceUnavailable)

	svc.billingService.pricingService.pricingData["bedrock/"+sku] = &LiteLLMModelPricing{InputCostPerToken: .01, OutputCostPerToken: .02}
	price, err := svc.HaikuAttemptPricing(ctx, key, &account, public, sku)
	require.NoError(t, err)
	require.Equal(t, sku, price.Model())
	require.Equal(t, .01, price.card.BasePricing.InputPricePerToken)

	operatorRate := .03
	group.ModelPricing = []ChannelModelPricing{{Models: []string{public}, InputPrice: &operatorRate}}
	price, err = svc.HaikuAttemptPricing(ctx, key, &account, public, sku)
	require.NoError(t, err)
	require.Equal(t, operatorRate, price.card.BasePricing.InputPricePerToken)
	require.Equal(t, .02, price.card.BasePricing.OutputPricePerToken)
	require.Equal(t, sku, price.Model())
}

func TestHaikuVertexPriceWithSameModelName(t *testing.T) {
	const model = "claude-haiku-5-5"
	account := &Account{Platform: PlatformAnthropic, Type: AccountTypeServiceAccount}
	svc := newInflightEstimateGateway(t, nil)
	key := &APIKey{Group: &Group{Platform: PlatformAnthropic, RateMultiplier: 1}}
	catalog := &PricingService{pricingData: map[string]*LiteLLMModelPricing{
		model: {LiteLLMProvider: "anthropic", InputCostPerToken: .05},
	}}
	svc.billingService.pricingService = catalog
	_, err := svc.HaikuAttemptPricing(context.Background(), key, account, model, model)
	require.ErrorIs(t, err, ErrBillingPriceUnavailable)
	catalog.pricingData["vertex_ai/"+model] = &LiteLLMModelPricing{InputCostPerToken: .08}
	price, err := svc.HaikuAttemptPricing(context.Background(), key, account, model, model)
	require.NoError(t, err)
	require.Equal(t, .08, price.card.BasePricing.InputPricePerToken)
}
