package service

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

type groupWindowAccountReaderStub struct {
	AccountRepository
	rows []GroupWorkspaceAccount
}

func (r groupWindowAccountReaderStub) ListGroupWorkspaceAccounts(_ context.Context, _ []int64) ([]GroupWorkspaceAccount, error) {
	return r.rows, nil
}

func TestGroupWorkspaceWindowsAverageActualSnapshots(t *testing.T) {
	now := time.Now()
	account := func(id int64, platform string, active bool, extra map[string]any) GroupWorkspaceAccount {
		return GroupWorkspaceAccount{GroupID: 10, Account: Account{
			ID: id, Platform: platform, Type: AccountTypeOAuth, Status: StatusActive, Schedulable: active, Extra: extra,
		}}
	}
	claude := account(4, PlatformAnthropic, true, map[string]any{
		"session_window_utilization": .6, "passive_usage_7d_utilization": 0.0,
		"passive_usage_7d_reset": float64(now.Add(48 * time.Hour).Unix()),
	})
	r := groupWindowAccountReaderStub{rows: []GroupWorkspaceAccount{
		account(1, PlatformOpenAI, true, map[string]any{
			"codex_5h_used_percent": 120.0, "codex_7d_used_percent": 60.0, "quota_limit": 100.0, "quota_used": 30.0,
		}),
		account(2, PlatformOpenAI, true, nil),
		account(3, PlatformOpenAI, false, map[string]any{"codex_5h_used_percent": 0.0, "quota_limit": 1000.0}),
		claude,
		account(5, PlatformGemini, true, nil),
	}}
	s := &AccountUsageService{accountRepo: r}
	result, err := s.GetGroupWorkspaceWindows(context.Background(), []int64{10, 11}, false)
	require.NoError(t, err)
	window := result[10]
	require.Equal(t, 3, window.Tracked)
	require.Equal(t, 1, window.Pending)
	require.Equal(t, 2, window.FiveHour.Sampled)
	require.Equal(t, 20.0, *window.FiveHour.Remaining)
	require.Equal(t, 70.0, *window.SevenDay.Remaining)
	require.Equal(t, 90.0, *window.FiveHour.Used)
	require.Equal(t, 30.0, *window.SevenDay.Used)
	require.Equal(t, 70.0, window.QuotaRemaining)
	require.Equal(t, 100.0, window.QuotaLimit)
	require.Empty(t, window.Accounts)
	require.Zero(t, result[11].Tracked)
	require.Nil(t, result[11].FiveHour.Remaining)
	require.Nil(t, result[11].FiveHour.Used)

	result, err = s.GetGroupWorkspaceWindows(context.Background(), []int64{10}, true)
	require.NoError(t, err)
	require.Len(t, result[10].Accounts, 4)
	require.Nil(t, result[10].Accounts[1].FiveHour)
}

func TestGroupWorkspaceExpiredWindow(t *testing.T) {
	now := time.Now()
	s := &AccountUsageService{}
	expired := now.Add(-time.Hour).UTC().Format(time.RFC3339)
	a := &Account{Platform: PlatformOpenAI, Type: AccountTypeOAuth, Extra: map[string]any{
		"codex_5h_used_percent": 100.0, "codex_5h_reset_at": expired,
	}}
	fiveHour, sevenDay, supported := s.storedGroupWorkspaceWindows(a, now)
	require.True(t, supported)
	require.NotNil(t, fiveHour)
	require.Zero(t, fiveHour.Utilization)
	require.Nil(t, fiveHour.ResetsAt)
	require.Nil(t, sevenDay)
}
