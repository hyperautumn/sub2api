package repository

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/lib/pq"
)

var _ service.CustomerWorkspaceRepository = (*apiKeyRepository)(nil)
var workspaceLocation = time.FixedZone("Asia/Singapore", 8*60*60)

func (r *apiKeyRepository) LoadCustomerWorkspace(ctx context.Context, userID, keyID int64) (*service.CustomerWorkspacePolicy, *service.CustomerWorkspaceKeyPolicy, error) {
	var user, key []byte
	err := scanSingleRow(ctx, r.sql, `SELECT
		(SELECT policy FROM customer_workspace_policies WHERE user_id=$1),
		(SELECT p.policy FROM customer_workspace_key_policies p
		 JOIN api_keys k ON k.id=p.api_key_id AND k.user_id=$1 AND k.deleted_at IS NULL
		 WHERE p.api_key_id=$2)`, []any{userID, keyID}, &user, &key)
	if err != nil {
		return nil, nil, err
	}
	var p *service.CustomerWorkspacePolicy
	var k *service.CustomerWorkspaceKeyPolicy
	if len(user) > 0 {
		if err := json.Unmarshal(user, &p); err != nil {
			return nil, nil, err
		}
	}
	if len(key) > 0 {
		if err := json.Unmarshal(key, &k); err != nil {
			return nil, nil, err
		}
	}
	return p, k, nil
}

func (r *apiKeyRepository) SaveCustomerWorkspace(ctx context.Context, userID int64, policy service.CustomerWorkspacePolicy, section string) error {
	var update any = policy
	switch section {
	case "pricing":
		update = map[string]any{"limits": policy.Limits, "models": policy.Models, "discount": policy.Discount}
	case "access":
		update = map[string]any{"allowed_models": policy.AllowedModels}
	case "all":
	default:
		return service.ErrCustomerWorkspacePolicy
	}
	payload, err := json.Marshal(update)
	if err != nil {
		return err
	}
	_, err = r.sql.ExecContext(ctx, `INSERT INTO customer_workspace_policies (user_id, policy) VALUES ($1,$2)
		ON CONFLICT (user_id) DO UPDATE SET policy=CASE WHEN $3 THEN EXCLUDED.policy
			ELSE customer_workspace_policies.policy || EXCLUDED.policy END`, userID, string(payload), section == "all")
	return err
}

func (r *apiKeyRepository) SaveCustomerWorkspaceKey(ctx context.Context, userID, keyID int64, policy service.CustomerWorkspaceKeyPolicy) error {
	payload, err := json.Marshal(policy)
	if err != nil {
		return err
	}
	result, err := r.sql.ExecContext(ctx, `WITH owned AS (
		SELECT id, user_id FROM api_keys WHERE id=$1 AND user_id=$2 AND deleted_at IS NULL FOR UPDATE
	), customer AS (
		INSERT INTO customer_workspace_policies (user_id, policy) SELECT user_id, '{}'::jsonb FROM owned
		ON CONFLICT (user_id) DO NOTHING
	)
	INSERT INTO customer_workspace_key_policies (api_key_id, policy) SELECT id, $3 FROM owned
	ON CONFLICT (api_key_id) DO UPDATE SET policy=EXCLUDED.policy`, keyID, userID, string(payload))
	if err != nil {
		return err
	}
	n, err := result.RowsAffected()
	if err == nil && n == 0 {
		return service.ErrAPIKeyNotFound
	}
	return err
}

func (r *apiKeyRepository) CreateManagedAPIKeys(ctx context.Context, userID int64, creations []service.ManagedAPIKeyCreation, maxActive int) error {
	tx, err := r.client.Tx(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	scoped := newAPIKeyRepositoryWithSQL(tx.Client(), tx.Client())
	var customerID int64
	err = scanSingleRow(ctx, scoped.sql, "SELECT id FROM users WHERE id=$1 FOR NO KEY UPDATE", []any{userID}, &customerID)
	if err != nil {
		return err
	}
	if maxActive > 0 {
		count, err := scoped.CountByUserID(ctx, userID)
		if err != nil {
			return err
		}
		if count+int64(len(creations)) > int64(maxActive) {
			return service.ErrAPIKeyCountExceeded
		}
	}
	for _, creation := range creations {
		if err := scoped.Create(ctx, creation.Key); err != nil {
			return err
		}
		if err := scoped.SaveCustomerWorkspaceKey(ctx, userID, creation.Key.ID, creation.Policy); err != nil {
			return err
		}
	}
	return tx.Commit()
}

type workspaceWindows struct{ now, minute, fiveHour, day, month time.Time }

func newWorkspaceWindows(now time.Time) workspaceWindows {
	local := now.In(workspaceLocation)
	return workspaceWindows{
		now: now, minute: now.Add(-time.Minute), fiveHour: now.Add(-5 * time.Hour),
		day:   time.Date(local.Year(), local.Month(), local.Day(), 0, 0, 0, 0, workspaceLocation),
		month: time.Date(local.Year(), local.Month(), 1, 0, 0, 0, 0, workspaceLocation),
	}
}

func (w workspaceWindows) read(ctx context.Context, db sqlExecutor, user int64, scope service.CustomerWorkspaceScope) (service.CustomerWorkspaceLimits, error) {
	var found service.CustomerWorkspaceLimits
	floor := w.now
	if scope.Limits.RPM > 0 || scope.Limits.TPM > 0 {
		floor = w.minute
	}
	if scope.Limits.FiveHour > 0 {
		floor = w.fiveHour
	}
	if scope.Limits.Day > 0 && w.day.Before(floor) {
		floor = w.day
	}
	if scope.Limits.Month > 0 && w.month.Before(floor) {
		floor = w.month
	}
	// Active estimates are held across window boundaries until settlement. RPM
	// counts admissions and TPM and spend use settlement time for completed work.
	err := scanSingleRow(ctx, db, `
		SELECT count(*) FILTER (WHERE admitted_at > $5),
			COALESCE(sum(tokens) FILTER (WHERE counted_at > $5 OR lease_until > $4), 0),
			count(*) FILTER (WHERE lease_until > $4),
			COALESCE(sum(cost) FILTER (WHERE counted_at > $6 OR lease_until > $4), 0),
			COALESCE(sum(cost) FILTER (WHERE counted_at >= $7 OR lease_until > $4), 0),
			COALESCE(sum(cost) FILTER (WHERE counted_at >= $8 OR lease_until > $4), 0)
		FROM customer_workspace_usage
		WHERE user_id=$1 AND ($2='' OR model=$2) AND ($3=0 OR api_key_id=$3)
			AND (counted_at >= $9 OR lease_until > $4)`,
		[]any{user, scope.Model, scope.KeyID, w.now, w.minute, w.fiveHour, w.day, w.month, floor}, &found.RPM, &found.TPM, &found.Concurrency, &found.FiveHour, &found.Day, &found.Month)
	return found, err
}

func (r *apiKeyRepository) CustomerWorkspaceMeters(ctx context.Context, userID int64, scopes []service.CustomerWorkspaceScope) ([]service.CustomerWorkspaceMeter, error) {
	result := make([]service.CustomerWorkspaceMeter, 0, len(scopes))
	w := newWorkspaceWindows(time.Now())
	for _, scope := range scopes {
		used, err := w.read(ctx, r.sql, userID, scope)
		if err != nil {
			return nil, err
		}
		result = append(result, service.CustomerWorkspaceMeter{Scope: scope, Used: used})
	}
	return result, nil
}

func (w workspaceWindows) check(scope service.CustomerWorkspaceScope, used service.CustomerWorkspaceLimits, admission service.CustomerWorkspaceAdmission) error {
	limit := scope.Limits
	name := scope.Name
	if limit.RPM > 0 && used.RPM >= limit.RPM {
		return service.CustomerWorkspaceLimitError(name, "RPM", time.Time{})
	}
	if limit.TPM > 0 && admission.Tokens > limit.TPM-used.TPM {
		return service.CustomerWorkspaceLimitError(name, "TPM", time.Time{})
	}
	if limit.Concurrency > 0 && used.Concurrency >= limit.Concurrency {
		return service.CustomerWorkspaceLimitError(name, "concurrency", time.Time{})
	}
	exceeded := func(maximum, consumed float64) bool {
		return maximum > 0 && (consumed >= maximum || service.QuantizeUsageBillingAmount(consumed+admission.Cost) > maximum)
	}
	if exceeded(limit.FiveHour, used.FiveHour) {
		return service.CustomerWorkspaceLimitError(name, "5h spend", time.Time{})
	}
	if exceeded(limit.Day, used.Day) {
		var reset time.Time
		if admission.Cost <= limit.Day {
			reset = w.day.AddDate(0, 0, 1)
		}
		return service.CustomerWorkspaceLimitError(name, "daily spend", reset)
	}
	if exceeded(limit.Month, used.Month) {
		var reset time.Time
		if admission.Cost <= limit.Month {
			reset = w.month.AddDate(0, 1, 0)
		}
		return service.CustomerWorkspaceLimitError(name, "monthly spend", reset)
	}
	return nil
}

func lockCustomerWorkspace(ctx context.Context, tx *sql.Tx, userID int64) error {
	_, err := tx.ExecContext(ctx, `SELECT pg_advisory_xact_lock(hashtextextended('customer-workspace:' || $1::bigint::text, 0))`, userID)
	return err
}

func (r *apiKeyRepository) AdmitCustomerWorkspace(ctx context.Context, admission service.CustomerWorkspaceAdmission) (int64, error) {
	db, ok := r.sql.(*sql.DB)
	if !ok {
		return 0, errors.New("workspace admission requires the SQL connection pool")
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer func() { _ = tx.Rollback() }()
	// Serialize admits for the same customer across all keys and app nodes.
	if err := lockCustomerWorkspace(ctx, tx, admission.UserID); err != nil {
		return 0, err
	}
	var now time.Time
	if err := tx.QueryRowContext(ctx, `SELECT clock_timestamp()`).Scan(&now); err != nil {
		return 0, err
	}
	w := newWorkspaceWindows(now)
	for _, scope := range admission.Scopes {
		used, err := w.read(ctx, tx, admission.UserID, scope)
		if err != nil {
			return 0, err
		}
		if err := w.check(scope, used, admission); err != nil {
			return 0, err
		}
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM customer_workspace_usage
		WHERE user_id=$1 AND counted_at < $2 AND (lease_until IS NULL OR lease_until < $3)`,
		admission.UserID, now.AddDate(0, 0, -33), now); err != nil {
		return 0, err
	}
	var id int64
	err = tx.QueryRowContext(ctx, `INSERT INTO customer_workspace_usage
		(user_id, api_key_id, model, admitted_at, counted_at, lease_until, tokens, cost)
		VALUES ($1,$2,$3,$4::timestamptz,$4::timestamptz,$4::timestamptz + interval '2 minutes',$5,$6) RETURNING id`,
		admission.UserID, admission.KeyID, admission.Model, now, admission.Tokens, admission.Cost).Scan(&id)
	if err != nil {
		return 0, err
	}
	if err := tx.Commit(); err != nil {
		return 0, err
	}
	return id, nil
}

func (r *apiKeyRepository) RenewCustomerWorkspace(ctx context.Context, id int64) error {
	_, err := r.sql.ExecContext(ctx, `UPDATE customer_workspace_usage SET lease_until=clock_timestamp()+interval '2 minutes'
		WHERE id=$1 AND lease_until IS NOT NULL`, id)
	return err
}

func (r *apiKeyRepository) ReleaseCustomerWorkspace(ctx context.Context, id int64) error {
	_, err := r.sql.ExecContext(ctx, `UPDATE customer_workspace_usage SET lease_until=NULL, tokens=0, cost=0
		WHERE id=$1 AND lease_until IS NOT NULL`, id)
	return err
}

func (r *apiKeyRepository) DiscardCustomerWorkspaceAttempt(ctx context.Context, id int64) error {
	_, err := r.sql.ExecContext(ctx, `DELETE FROM customer_workspace_usage WHERE id=$1 AND lease_until IS NOT NULL`, id)
	return err
}

func settleCustomerWorkspace(ctx context.Context, tx *sql.Tx, cmd *service.UsageBillingCommand) error {
	if cmd.WorkspaceReservationID != 0 {
		tokens := int64(cmd.InputTokens) + int64(cmd.OutputTokens) + int64(cmd.CacheCreationTokens) + int64(cmd.CacheReadTokens)
		if _, err := tx.ExecContext(ctx, `UPDATE customer_workspace_usage
			SET lease_until=NULL, counted_at=clock_timestamp(), tokens=$2, cost=$3
			WHERE id=$1 AND user_id=$4 AND api_key_id=$5`, cmd.WorkspaceReservationID, tokens, cmd.WorkspaceBaseCost, cmd.UserID, cmd.APIKeyID); err != nil {
			return fmt.Errorf("settle customer usage: %w", err)
		}
	}
	if cmd.WorkspaceDiscount != nil {
		if cmd.WorkspaceUsageLog != nil {
			// The usage detail must be as durable as the associated balance deduction.
			if _, err := (&usageLogRepository{sql: tx}).createSingle(ctx, tx, cmd.WorkspaceUsageLog); err != nil {
				return fmt.Errorf("record customer billing detail: %w", err)
			}
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO customer_workspace_charges (api_key_id, request_id, cost, discount)
			VALUES ($1,$2,$3,$4)`, cmd.APIKeyID, cmd.RequestID, cmd.BalanceCost, *cmd.WorkspaceDiscount); err != nil {
			return fmt.Errorf("record customer charge: %w", err)
		}
	}
	return nil
}

// Keep uncapped spending on the same cost basis as customer billing.
const customerWorkspaceCharged = "COALESCE(c.cost, ul.actual_cost)"

func (r *apiKeyRepository) ReadManagedAPIKeySpending(ctx context.Context, userID int64, keyIDs, cumulativeIDs []int64, now time.Time) (map[int64]service.ManagedAPIKeySpending, error) {
	result := make(map[int64]service.ManagedAPIKeySpending, len(keyIDs))
	if len(keyIDs) == 0 {
		return result, nil
	}
	rows, err := r.sql.QueryContext(ctx, `SELECT ul.api_key_id,
		COALESCE(SUM(`+customerWorkspaceCharged+`) FILTER (WHERE ul.created_at > $3), 0),
		COALESCE(SUM(`+customerWorkspaceCharged+`) FILTER (WHERE ul.created_at > $4), 0),
		COALESCE(SUM(`+customerWorkspaceCharged+`) FILTER (WHERE ul.created_at >= $8), 0),
		COALESCE(SUM(`+customerWorkspaceCharged+`) FILTER (WHERE ul.created_at > $5), 0),
		COALESCE(SUM(`+customerWorkspaceCharged+`) FILTER (WHERE ul.api_key_id = ANY($7)), 0)
		FROM usage_logs ul
		LEFT JOIN customer_workspace_charges c USING (api_key_id, request_id)
		WHERE ul.user_id = $1 AND ul.api_key_id = ANY($2) AND ul.created_at <= $6
		  AND (ul.created_at > $5 OR ul.api_key_id = ANY($7))
		GROUP BY ul.api_key_id`,
		userID, pq.Array(keyIDs), now.Add(-service.RateLimitWindow5h), now.Add(-service.RateLimitWindow1d),
		now.Add(-service.RateLimitWindow7d), now, pq.Array(cumulativeIDs), newWorkspaceWindows(now).day)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var keyID int64
		var spending service.ManagedAPIKeySpending
		if err := rows.Scan(&keyID, &spending.FiveHour, &spending.OneDay, &spending.Today, &spending.SevenDay, &spending.Total); err != nil {
			return nil, err
		}
		result[keyID] = spending
	}
	return result, rows.Err()
}

func (r *apiKeyRepository) ReadCustomerWorkspaceBilling(ctx context.Context, user, key int64, start, end time.Time, limit, offset int, summary bool) (service.CustomerWorkspaceBill, error) {
	out := service.CustomerWorkspaceBill{Rows: []service.CustomerWorkspaceBillRow{}}
	const scope = `
		FROM usage_logs ul
		LEFT JOIN customer_workspace_charges c USING (api_key_id, request_id)
		LEFT JOIN api_keys k ON k.id=ul.api_key_id
		WHERE ul.user_id=$1 AND ($2=0 OR ul.api_key_id=$2) AND ul.created_at >= $3 AND ul.created_at < $4`
	var rows *sql.Rows
	var err error
	if summary {
		rows, err = r.sql.QueryContext(ctx, `SELECT ul.api_key_id, COALESCE(k.name,''), count(*),
			SUM(ul.input_tokens), SUM(ul.output_tokens), COALESCE(SUM(ul.cache_creation_tokens),0),
			COALESCE(SUM(ul.cache_read_tokens),0), SUM(ul.actual_cost), SUM(`+customerWorkspaceCharged+`)`+scope+
			` GROUP BY ul.api_key_id, k.name ORDER BY ul.api_key_id`, user, key, start, end)
		if err != nil {
			return out, err
		}
		defer func() { _ = rows.Close() }()
		for rows.Next() {
			var v service.CustomerWorkspaceBillTotal
			if err := rows.Scan(&v.KeyID, &v.KeyName, &v.Requests, &v.InputTokens, &v.OutputTokens,
				&v.CacheCreationTokens, &v.CacheReadTokens, &v.BaseCost, &v.Charged); err != nil {
				return out, err
			}
			out.ByKey = append(out.ByKey, v)
			out.Total += v.Requests
		}
		return out, rows.Err()
	}
	if err := scanSingleRow(ctx, r.sql, `SELECT count(*) FROM usage_logs
		WHERE user_id=$1 AND ($2=0 OR api_key_id=$2) AND created_at >= $3 AND created_at < $4`, []any{user, key, start, end}, &out.Total); err != nil {
		return out, err
	}
	rows, err = r.sql.QueryContext(ctx, `SELECT ul.id, ul.api_key_id, COALESCE(k.name,''), COALESCE(ul.request_id,''),
		COALESCE(NULLIF(ul.requested_model,''),ul.model), ul.input_tokens, ul.output_tokens,
		COALESCE(ul.cache_creation_tokens,0), COALESCE(ul.cache_read_tokens,0), ul.actual_cost,
		`+customerWorkspaceCharged+`, c.discount, ul.created_at`+scope+
		` ORDER BY ul.created_at DESC, ul.id DESC LIMIT $5 OFFSET $6`, user, key, start, end, limit, offset)
	if err != nil {
		return out, err
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var v service.CustomerWorkspaceBillRow
		if err := rows.Scan(&v.ID, &v.KeyID, &v.KeyName, &v.RequestID, &v.Model, &v.InputTokens,
			&v.OutputTokens, &v.CacheCreationTokens, &v.CacheReadTokens, &v.BaseCost, &v.Charged, &v.Discount, &v.CreatedAt); err != nil {
			return out, err
		}
		out.Rows = append(out.Rows, v)
	}
	return out, rows.Err()
}
