package service

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestCustomerWorkspacePolicyScopes(t *testing.T) {
	user := &User{RPMLimit: 120, Concurrency: 10}
	policy := &CustomerWorkspacePolicy{
		Limits: CustomerWorkspaceLimits{TPM: 30000, Day: 80},
		Models: map[string]CustomerWorkspaceRule{
			"sonnet": {Limits: CustomerWorkspaceLimits{RPM: 40, TPM: 10000, Concurrency: 8, Day: 50}},
		},
	}
	ratio := &CustomerWorkspaceKeyPolicy{Mode: CustomerWorkspaceRatio, Ratio: .2}
	require.NoError(t, policy.Validate())
	require.NoError(t, ratio.Validate())
	got := CustomerWorkspaceScopes(user, 15, "sonnet", policy, ratio)
	require.Len(t, got, 4)
	require.Equal(t, CustomerWorkspaceLimits{RPM: 24, TPM: 6000, Concurrency: 2, Day: 16}, got[2].Limits)
	require.Equal(t, CustomerWorkspaceLimits{RPM: 8, TPM: 2000, Concurrency: 1, Day: 10}, got[3].Limits)

	got = CustomerWorkspaceScopes(user, 15, "sonnet", policy, &CustomerWorkspaceKeyPolicy{
		Mode:   CustomerWorkspaceManual,
		Limits: CustomerWorkspaceLimits{TPM: 50000},
		Models: map[string]CustomerWorkspaceLimits{"sonnet": {Day: 90, Concurrency: 1}},
	})
	require.Equal(t, CustomerWorkspaceLimits{TPM: 30000}, got[2].Limits)
	require.Equal(t, CustomerWorkspaceLimits{Concurrency: 1, Day: 50}, got[3].Limits)

	got = CustomerWorkspaceScopes(user, 15, "sonnet", policy, &CustomerWorkspaceKeyPolicy{Mode: CustomerWorkspaceInherit})
	require.Len(t, got, 2)
}

func TestCustomerWorkspaceDiscountOnlyAffectsBalance(t *testing.T) {
	base, model := 0.8, 0.5
	policy := &CustomerWorkspacePolicy{Discount: &base, Models: map[string]CustomerWorkspaceRule{"sonnet": {Discount: &model}}}
	require.Equal(t, 0.5, *policy.DiscountFor("sonnet"))
	require.Equal(t, 0.8, *policy.DiscountFor("other"))
	request := NewCustomerWorkspaceRequest(nil, 0, &model)
	ctx := WithCustomerWorkspaceRequest(context.Background(), request)
	p := &postUsageBillingParams{
		WorkspaceRequest: CustomerWorkspaceRequestFromContext(ctx),
		Cost:             &CostBreakdown{ActualCost: 8, TotalCost: 4},
		User:             &User{ID: 1}, APIKey: &APIKey{ID: 2}, Account: &Account{ID: 3},
	}
	cmd := buildUsageBillingCommand("workspace-discount", &UsageLog{}, p)
	require.Equal(t, float64(4), cmd.BalanceCost)
	require.Equal(t, float64(8), cmd.WorkspaceBaseCost)
	require.Equal(t, float64(8), p.Cost.ActualCost)
	require.Equal(t, &model, cmd.WorkspaceDiscount)
	p.IsSubscriptionBill = true
	p.Subscription = &UserSubscription{ID: 4}
	cmd = buildUsageBillingCommand("workspace-subscription", &UsageLog{}, p)
	require.Equal(t, float64(8), cmd.SubscriptionCost)
	require.Zero(t, cmd.BalanceCost)
	require.Nil(t, cmd.WorkspaceDiscount)
}
