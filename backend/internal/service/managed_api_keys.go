package service

import (
	"context"
	"crypto/rand"
	"fmt"
	"time"
)

const ManagedAPIKeyBatchLimit = 20

type ManagedAPIKeyBatch struct {
	Template  CreateAPIKeyRequest
	Count     int
	SourceIDs []int64
}

type ManagedAPIKeyCreation struct {
	Key    *APIKey
	Policy CustomerWorkspaceKeyPolicy
}

type ManagedAPIKeySpending struct {
	FiveHour float64 `json:"five_hour"`
	OneDay   float64 `json:"one_day"`
	Today    float64 `json:"today"`
	SevenDay float64 `json:"seven_day"`
	Total    float64 `json:"total"`
}

type ManagedAPIKeySpendingReader interface {
	ReadManagedAPIKeySpending(ctx context.Context, userID int64, keyIDs, cumulativeIDs []int64, now time.Time) (map[int64]ManagedAPIKeySpending, error)
}

type managedAPIKeyRepository interface {
	CustomerWorkspaceRepository
	CreateManagedAPIKeys(context.Context, int64, []ManagedAPIKeyCreation, int) error
}

func (s *APIKeyService) CreateManagedAPIKeys(ctx context.Context, userID int64, batch ManagedAPIKeyBatch) ([]*APIKey, error) {
	if batch.Count < 0 || max(batch.Count, len(batch.SourceIDs)) > ManagedAPIKeyBatchLimit ||
		(batch.Count == 0) == (len(batch.SourceIDs) == 0) {
		return nil, ErrCustomerWorkspacePolicy
	}
	user, err := s.CustomerWorkspaceUser(ctx, userID)
	if err != nil {
		return nil, err
	}
	repo, ok := s.apiKeyRepo.(managedAPIKeyRepository)
	if !ok {
		return nil, ErrBillingServiceUnavailable
	}
	batchID := rand.Text()[:10]
	keys := make([]*APIKey, 0, max(batch.Count, len(batch.SourceIDs)))
	creations := make([]ManagedAPIKeyCreation, 0, cap(keys))
	policy := CustomerWorkspaceKeyPolicy{Mode: CustomerWorkspaceInherit}
	for i := range batch.Count {
		input := batch.Template
		if input.Name == "" {
			input.Name = fmt.Sprintf("API Key-%s-%02d", batchID, i+1)
		}
		if err := validateCreateAPIKeyRequest(input); err != nil {
			return nil, err
		}
		key, err := s.prepareAPIKey(ctx, user, input)
		if err != nil {
			return nil, err
		}
		keys = append(keys, key)
		creations = append(creations, ManagedAPIKeyCreation{Key: key, Policy: policy})
	}
	seen := make(map[int64]bool, len(batch.SourceIDs))
	for _, sourceID := range batch.SourceIDs {
		if sourceID <= 0 || seen[sourceID] {
			return nil, ErrCustomerWorkspacePolicy
		}
		seen[sourceID] = true
		source, err := s.apiKeyRepo.GetByID(ctx, sourceID)
		if err != nil {
			return nil, err
		}
		if source.UserID != userID {
			return nil, ErrAPIKeyNotFound
		}
		input := CreateAPIKeyRequest{
			Name:    fmt.Sprintf("API Key-%d-copy-%s", sourceID, batchID),
			GroupID: source.GroupID, IPWhitelist: source.IPWhitelist, IPBlacklist: source.IPBlacklist,
			Quota: source.Quota, RateLimit5h: source.RateLimit5h, RateLimit1d: source.RateLimit1d, RateLimit7d: source.RateLimit7d,
			StartInactive: source.GroupID == nil || !source.IsActive() || source.IsExpired(),
		}
		key, err := s.prepareAPIKey(ctx, user, input)
		if err != nil {
			return nil, err
		}
		key.ExpiresAt = source.ExpiresAt
		_, sourcePolicy, err := repo.LoadCustomerWorkspace(ctx, userID, sourceID)
		if err != nil {
			return nil, err
		}
		keyPolicy := policy
		if sourcePolicy != nil {
			keyPolicy = *sourcePolicy
		}
		keys = append(keys, key)
		creations = append(creations, ManagedAPIKeyCreation{Key: key, Policy: keyPolicy})
	}
	if err := s.checkAPIKeyCreateLimits(ctx, userID, len(keys)); err != nil {
		return nil, err
	}
	maxActive := 0
	if s.cfg != nil {
		maxActive = s.cfg.APIKeyCreate.MaxActivePerUser
	}
	if err := repo.CreateManagedAPIKeys(ctx, userID, creations, maxActive); err != nil {
		return nil, err
	}
	for _, key := range keys {
		s.InvalidateAuthCacheByKey(ctx, key.Key)
		s.compileAPIKeyIPRules(key)
	}
	return keys, nil
}
