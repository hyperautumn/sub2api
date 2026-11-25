package repository

import (
	"context"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/service"
)

// The day claim, high watermark and aggregates commit together. A completed day
// (including an empty one) stays fixed when another instance runs the job again.
const sampleClaudeCodeVersions = `
WITH claimed AS (
    INSERT INTO claude_code_sample_days (sample_day, watermark)
    SELECT $1::date, COALESCE(MAX(id), 0)
    FROM usage_logs
    WHERE created_at >= $2 AND created_at < $3
      AND NOT EXISTS (SELECT 1 FROM claude_code_sample_days WHERE sample_day = $1::date)
    ON CONFLICT DO NOTHING RETURNING watermark
), requests AS (
    SELECT DISTINCT ON (l.api_key_id, l.request_id)
        l.api_key_id, l.created_at, l.id,
        substring(lower(l.user_agent) from '^claude-cli/([0-9]{1,10}\.[0-9]{1,10}\.[0-9]{1,10})(?:$|[[:space:]()+-])') AS version
    FROM claimed c JOIN usage_logs l ON l.id <= c.watermark
    WHERE l.created_at >= $2 AND l.created_at < $3
      AND l.inbound_endpoint = '/v1/messages' AND l.request_id <> ''
      AND lower(l.user_agent) LIKE 'claude-cli/%'
    ORDER BY l.api_key_id, l.request_id, l.created_at DESC, l.id DESC
), buckets AS (
    SELECT *, date_trunc('hour', created_at AT TIME ZONE 'Asia/Singapore') AS hour
    FROM requests WHERE version IS NOT NULL
), rounds AS (
    SELECT *, row_number() OVER (
        PARTITION BY api_key_id, hour ORDER BY created_at DESC, id DESC
    ) AS round FROM buckets
), sample AS (
    SELECT * FROM rounds ORDER BY round, hour DESC, api_key_id LIMIT 100
)
INSERT INTO claude_code_version_samples (sample_day, version, first_seen, last_seen, sample_count, key_count)
SELECT $1::date, version, MIN(created_at), MAX(created_at), COUNT(*), COUNT(DISTINCT api_key_id)
FROM sample GROUP BY version`

func (r *dashboardAggregationRepository) SampleClaudeCodeVersions(ctx context.Context, start, end time.Time) error {
	_, err := r.sql.ExecContext(ctx, sampleClaudeCodeVersions, start.Format(time.DateOnly), start, end)
	return err
}

func (r *groupRepository) ListClaudeCodeVersions(ctx context.Context) ([]service.ClaudeCodeVersionObservation, error) {
	rows, err := r.sql.QueryContext(ctx, `
		WITH latest AS (SELECT MAX(sample_day) AS day FROM claude_code_sample_days)
		SELECT version, MIN(first_seen), MAX(last_seen), to_char(latest.day, 'YYYY-MM-DD'),
		       COALESCE(MAX(sample_count) FILTER (WHERE sample_day = latest.day), 0),
		       COALESCE(MAX(key_count) FILTER (WHERE sample_day = latest.day), 0)
		FROM claude_code_version_samples CROSS JOIN latest
		GROUP BY version, latest.day ORDER BY MAX(last_seen) DESC, version`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	observations := make([]service.ClaudeCodeVersionObservation, 0)
	for rows.Next() {
		var v service.ClaudeCodeVersionObservation
		if err := rows.Scan(&v.Version, &v.FirstSeen, &v.LastSeen, &v.SampleDay, &v.SampleCount, &v.KeyCount); err != nil {
			return nil, err
		}
		observations = append(observations, v)
	}
	return observations, rows.Err()
}
