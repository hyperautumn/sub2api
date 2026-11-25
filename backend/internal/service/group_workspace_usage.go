package service

import (
	"context"
	"math"
	"time"

	"golang.org/x/sync/errgroup"
)

// GroupWorkspaceAccount holds the non-credential fields required by the group
// window view. Account.Extra stays within the repository and service.
type GroupWorkspaceAccount struct {
	GroupID int64
	Account Account
}

type groupWorkspaceAccountReader interface {
	ListGroupWorkspaceAccounts(context.Context, []int64) ([]GroupWorkspaceAccount, error)
}

type GroupWorkspaceWindow struct {
	Remaining *float64 `json:"remaining"`
	Used      *float64 `json:"used"`
	Sampled   int      `json:"sampled"`
}

type GroupWorkspaceWindowAccount struct {
	ID          int64          `json:"id"`
	Name        string         `json:"name"`
	Platform    string         `json:"platform"`
	Type        string         `json:"type"`
	Status      string         `json:"status"`
	Schedulable bool           `json:"schedulable"`
	RateLimited bool           `json:"rate_limited"`
	FiveHour    *UsageProgress `json:"five_hour"`
	SevenDay    *UsageProgress `json:"seven_day"`
}

type GroupWorkspaceWindowSummary struct {
	GroupID        int64                         `json:"group_id"`
	Tracked        int                           `json:"tracked"`
	Pending        int                           `json:"pending"`
	FiveHour       GroupWorkspaceWindow          `json:"five_hour"`
	SevenDay       GroupWorkspaceWindow          `json:"seven_day"`
	QuotaRemaining float64                       `json:"quota_remaining"`
	QuotaLimit     float64                       `json:"quota_limit"`
	Accounts       []GroupWorkspaceWindowAccount `json:"accounts,omitempty"`
}

func (s *AccountUsageService) GetGroupWorkspaceWindows(ctx context.Context, groupIDs []int64, details bool) (map[int64]*GroupWorkspaceWindowSummary, error) {
	reader, ok := s.accountRepo.(groupWorkspaceAccountReader)
	if !ok {
		return nil, ErrBillingServiceUnavailable
	}
	rows, err := reader.ListGroupWorkspaceAccounts(ctx, groupIDs)
	if err != nil {
		return nil, err
	}
	results := make(map[int64]*GroupWorkspaceWindowSummary, len(groupIDs))
	for _, id := range groupIDs {
		results[id] = &GroupWorkspaceWindowSummary{GroupID: id}
	}
	now := time.Now()
	for i := range rows {
		account := &rows[i].Account
		summary := results[rows[i].GroupID]
		if summary == nil {
			continue
		}
		enabled := account.IsActive() && account.Schedulable
		if enabled {
			if limit := account.GetQuotaLimit(); limit > 0 {
				summary.QuotaLimit += limit
				summary.QuotaRemaining += math.Max(0, limit-account.GetQuotaUsed())
			}
		}
		fiveHour, sevenDay, supported := s.storedGroupWorkspaceWindows(account, now)
		if !supported {
			continue
		}
		if enabled {
			summary.Tracked++
			if fiveHour == nil || sevenDay == nil {
				summary.Pending++
			}
			addGroupWorkspaceWindow(&summary.FiveHour, fiveHour)
			addGroupWorkspaceWindow(&summary.SevenDay, sevenDay)
		}
		if details {
			summary.Accounts = append(summary.Accounts, GroupWorkspaceWindowAccount{
				ID: account.ID, Name: account.Name, Platform: account.Platform, Type: account.Type,
				Status: account.Status, Schedulable: account.IsSchedulable(), RateLimited: account.IsRateLimited(),
				FiveHour: fiveHour, SevenDay: sevenDay,
			})
		}
	}
	for _, summary := range results {
		for _, window := range []*GroupWorkspaceWindow{&summary.FiveHour, &summary.SevenDay} {
			if window.Sampled > 0 {
				*window.Remaining /= float64(window.Sampled)
				*window.Used /= float64(window.Sampled)
			}
		}
	}
	if details && s.usageLogRepo != nil {
		s.addGroupWorkspaceWindowStats(ctx, results, now)
	}
	return results, nil
}

func addGroupWorkspaceWindow(summary *GroupWorkspaceWindow, progress *UsageProgress) {
	if progress == nil {
		return
	}
	if summary.Remaining == nil {
		summary.Remaining = new(float64)
		summary.Used = new(float64)
	}
	*summary.Remaining += math.Max(0, math.Min(100, 100-progress.Utilization))
	*summary.Used += math.Max(0, progress.Utilization)
	summary.Sampled++
}

func (s *AccountUsageService) storedGroupWorkspaceWindows(account *Account, now time.Time) (fiveHour, sevenDay *UsageProgress, supported bool) {
	switch {
	case account.Platform == PlatformOpenAI && account.Type == AccountTypeOAuth:
		fiveHour = buildCodexUsageProgressFromExtra(account.Extra, "5h", now)
		sevenDay = buildCodexUsageProgressFromExtra(account.Extra, "7d", now)
	case supportsAnthropicPassiveUsage(account):
		if _, sampled := account.Extra["session_window_utilization"]; sampled || account.SessionWindowEnd != nil {
			fiveHour = s.estimateSetupTokenUsage(account).FiveHour
			if account.SessionWindowEnd == nil {
				fiveHour.Utilization = parseExtraFloat64(account.Extra["session_window_utilization"]) * 100
			}
		}
		sevenDay = buildPassiveUsageWindow(account.Extra, "passive_usage_7d_utilization", "passive_usage_7d_reset")
		if _, sampled := account.Extra["passive_usage_7d_utilization"]; sampled && sevenDay == nil {
			sevenDay = &UsageProgress{}
		}
	default:
		return nil, nil, false
	}

	for _, window := range []*UsageProgress{fiveHour, sevenDay} {
		if window != nil && window.ResetsAt != nil && !now.Before(*window.ResetsAt) {
			window.Utilization, window.RemainingSeconds, window.ResetsAt = 0, 0, nil
		}
	}
	return fiveHour, sevenDay, true
}

func (s *AccountUsageService) addGroupWorkspaceWindowStats(ctx context.Context, results map[int64]*GroupWorkspaceWindowSummary, now time.Time) {
	g, ctx := errgroup.WithContext(ctx)
	g.SetLimit(6)
	for _, summary := range results {
		for i := range summary.Accounts {
			account := &summary.Accounts[i]
			g.Go(func() error {
				for _, window := range []struct {
					progress *UsageProgress
					length   time.Duration
				}{{account.FiveHour, 5 * time.Hour}, {account.SevenDay, 7 * 24 * time.Hour}} {
					if window.progress == nil {
						continue
					}
					start := codexWindowStatsStart(window.progress, window.length, now)
					if stats, err := s.usageLogRepo.GetAccountWindowStats(ctx, account.ID, start); err == nil {
						window.progress.WindowStats = windowStatsFromAccountStats(stats)
					}
				}
				return nil
			})
		}
	}
	_ = g.Wait()
}
