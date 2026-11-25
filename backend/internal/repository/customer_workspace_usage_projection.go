package repository

import (
	"context"

	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/lib/pq"
)

// ApplyCustomerWorkspaceCharges projects the actual balance charge only for a
// customer's own usage details. Operational logs and group totals retain base cost.
func (r *usageLogRepository) ApplyCustomerWorkspaceCharges(ctx context.Context, logs []service.UsageLog) error {
	ids := make([]int64, 0, len(logs))
	for _, log := range logs {
		if log.ID > 0 {
			ids = append(ids, log.ID)
		}
	}
	if len(ids) == 0 {
		return nil
	}
	rows, err := r.sql.QueryContext(ctx, `SELECT ul.id, c.cost, c.discount
		FROM usage_logs ul JOIN customer_workspace_charges c USING (api_key_id, request_id)
		WHERE ul.id=ANY($1)`, pq.Array(ids))
	if err != nil {
		return err
	}
	defer func() { _ = rows.Close() }()
	type charge struct{ cost, discount float64 }
	charges := make(map[int64]charge)
	for rows.Next() {
		var id int64
		var c charge
		if err := rows.Scan(&id, &c.cost, &c.discount); err != nil {
			return err
		}
		charges[id] = c
	}
	if err := rows.Err(); err != nil {
		return err
	}
	for i := range logs {
		if c, ok := charges[logs[i].ID]; ok {
			logs[i].ActualCost = c.cost
			logs[i].RateMultiplier *= c.discount
		}
	}
	return nil
}
