package handler

import (
	"context"
	"net/http"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/stretchr/testify/require"
)

type workspaceAdmissionRepo struct {
	service.CustomerWorkspaceRepository
	policy    *service.CustomerWorkspacePolicy
	key       *service.CustomerWorkspaceKeyPolicy
	admission service.CustomerWorkspaceAdmission
	err       error
}

func (r *workspaceAdmissionRepo) LoadCustomerWorkspace(context.Context, int64, int64) (*service.CustomerWorkspacePolicy, *service.CustomerWorkspaceKeyPolicy, error) {
	return r.policy, r.key, nil
}

func (r *workspaceAdmissionRepo) AdmitCustomerWorkspace(_ context.Context, admission service.CustomerWorkspaceAdmission) (int64, error) {
	r.admission = admission
	return 0, r.err
}

type workspaceAdmissionEstimator struct{}

func (workspaceAdmissionEstimator) EstimateInflightReservation(context.Context, *service.APIKey, service.InflightEstimateRequest) (float64, bool) {
	return 2, true
}

func TestCustomerWorkspaceAdmissionUsesMappedModelAndBaseCost(t *testing.T) {
	discount := .5
	repo := &workspaceAdmissionRepo{
		policy: &service.CustomerWorkspacePolicy{
			AllowedModels: []string{"team-sonnet"},
			Models:        map[string]service.CustomerWorkspaceRule{"sonnet": {Discount: &discount, Limits: service.CustomerWorkspaceLimits{Day: 10}}},
		},
		key: &service.CustomerWorkspaceKeyPolicy{Mode: "ratio", Ratio: .2, AllowedModels: []string{"team-sonnet"}},
		err: service.CustomerWorkspaceLimitError("key_model", "daily spend", time.Now().Add(time.Hour)),
	}
	ctx := service.WithCustomerWorkspaceRepository(context.Background(), repo)
	apiKey := &service.APIKey{ID: 2, UserID: 1, User: &service.User{ID: 1}}
	req := tokenInflightEstimate("team-sonnet", []byte(`{"model":"team-sonnet","max_tokens":100,"input":"test"}`))
	req.WorkspaceModel = "sonnet"
	_, err := reserveCustomerWorkspace(ctx, workspaceAdmissionEstimator{}, apiKey, nil, req)
	status, _, message, retryAfter := billingErrorDetails(err)
	require.Equal(t, http.StatusTooManyRequests, status)
	require.Positive(t, retryAfter)
	require.Contains(t, message, "key_model")
	require.Equal(t, "sonnet", repo.admission.Model)
	require.Equal(t, float64(2), repo.admission.Cost)
	require.Equal(t, int64(req.BodyBytes+100), repo.admission.Tokens)
	require.Equal(t, float64(2), repo.admission.Scopes[1].Limits.Day)

	req = tokenInflightEstimate("team-sonnet", []byte(`{"model":"team-sonnet","Model":"other"}`))
	_, err = reserveCustomerWorkspace(ctx, workspaceAdmissionEstimator{}, apiKey, nil, req)
	require.ErrorIs(t, err, service.ErrCustomerWorkspaceModel)
}
