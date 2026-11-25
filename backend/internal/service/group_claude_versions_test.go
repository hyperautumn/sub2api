package service

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

type observedGroupRepo struct{ GroupRepository }

func (observedGroupRepo) ListClaudeCodeVersions(context.Context) ([]ClaudeCodeVersionObservation, error) {
	return []ClaudeCodeVersionObservation{{Version: "2.1.330"}}, nil
}

func TestClaudeGroupSettings(t *testing.T) {
	svc := &adminServiceImpl{groupRepo: observedGroupRepo{}}
	ctx := context.Background()
	require.NoError(t, svc.validateClaudeGroupOptions(ctx, PlatformAnthropic, true, "2.1.330", ""))
	require.Error(t, svc.validateClaudeGroupOptions(ctx, PlatformOpenAI, true, "", ""))
	require.Error(t, svc.validateClaudeGroupOptions(ctx, PlatformOpenAI, false, "2.1.330", "2.1.330"))
	require.Error(t, svc.validateClaudeGroupOptions(ctx, PlatformAnthropic, true, "2.1.331", ""))
	require.NoError(t, svc.validateClaudeGroupOptions(ctx, PlatformAnthropic, false, "", "2.1.330"))

	id := int64(2)
	key := &APIKey{Key: "fixture-key", ID: 4, GroupID: &id, UserID: 1, User: &User{ID: 1}, Group: &Group{ID: id, Platform: PlatformAnthropic, ClaudeSubagentRoutingEnabled: true, ClaudeCodeVersion: "2.1.330"}}
	keys := &APIKeyService{}
	payload, err := json.Marshal(APIKeyAuthCacheEntry{Snapshot: keys.snapshotFromAPIKey(ctx, key)})
	require.NoError(t, err)
	var cached APIKeyAuthCacheEntry
	require.NoError(t, json.Unmarshal(payload, &cached))
	got, used, err := keys.applyAuthCacheEntry(key.Key, &cached)
	require.NoError(t, err)
	require.True(t, used)
	require.True(t, got.Group.ClaudeSubagentRoutingEnabled)
}

func TestClaudeCodeVersionSamplePeriod(t *testing.T) {
	due := time.Date(2026, 11, 25, 17, 0, 0, 0, time.UTC) // 26th 01:00 SGT
	start, end := claudeSamplePeriod(due)
	require.Equal(t, "2026-11-25", start.Format(time.DateOnly))
	require.Equal(t, 24*time.Hour, end.Sub(start))
	prior, until := claudeSamplePeriod(due.Add(-time.Second))
	require.Equal(t, "2026-11-24", prior.Format(time.DateOnly))
	require.Equal(t, start, until)
}
