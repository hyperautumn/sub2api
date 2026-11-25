package repository

import (
	"context"
	"encoding/json"

	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/lib/pq"
)

func (r *accountRepository) ListGroupWorkspaceAccounts(ctx context.Context, groupIDs []int64) ([]service.GroupWorkspaceAccount, error) {
	rows, err := r.sql.QueryContext(ctx, `
		SELECT ag.group_id, a.id, a.name, a.platform, a.type, a.status, a.schedulable,
			a.rate_limit_reset_at, a.session_window_end, COALESCE(a.session_window_status,''),
			a.expires_at, a.auto_pause_on_expired, a.overload_until, a.temp_unschedulable_until,
			COALESCE(a.extra, '{}'::jsonb)
		FROM account_groups ag
		JOIN accounts a ON a.id=ag.account_id
		WHERE ag.group_id=ANY($1) AND a.deleted_at IS NULL
		ORDER BY ag.group_id, ag.priority, a.id`, pq.Array(groupIDs))
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var result []service.GroupWorkspaceAccount
	for rows.Next() {
		var member service.GroupWorkspaceAccount
		account := &member.Account
		var extra []byte
		if err := rows.Scan(&member.GroupID, &account.ID, &account.Name, &account.Platform, &account.Type,
			&account.Status, &account.Schedulable, &account.RateLimitResetAt, &account.SessionWindowEnd, &account.SessionWindowStatus,
			&account.ExpiresAt, &account.AutoPauseOnExpired, &account.OverloadUntil, &account.TempUnschedulableUntil, &extra); err != nil {
			return nil, err
		}
		if err := json.Unmarshal(extra, &account.Extra); err != nil {
			return nil, err
		}
		result = append(result, member)
	}
	return result, rows.Err()
}
