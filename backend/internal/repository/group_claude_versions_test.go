package repository

import (
	"context"
	"database/sql"
	"os"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/migrations"
	"github.com/stretchr/testify/require"
)

// A rollback keeps this test isolated even when several packages share a test DB.
func TestClaudeCodeVersionSamplePostgres(t *testing.T) {
	dsn := os.Getenv("SUB2API_WORKSPACE_TEST_DSN")
	if dsn == "" {
		t.Skip("set SUB2API_WORKSPACE_TEST_DSN for PostgreSQL tests")
	}
	db, err := sql.Open("postgres", dsn)
	require.NoError(t, err)
	defer db.Close()
	ctx := context.Background()
	tx, err := db.BeginTx(ctx, nil)
	require.NoError(t, err)
	defer tx.Rollback()
	_, err = tx.Exec(`CREATE SCHEMA claude_version_sample_test; SET LOCAL search_path = claude_version_sample_test;
		CREATE TABLE groups (id bigint);
		CREATE TABLE usage_logs (id bigint, api_key_id bigint, request_id text, created_at timestamptz, inbound_endpoint text, user_agent text)`)
	require.NoError(t, err)
	ddl, err := migrations.FS.ReadFile("252_group_claude_subagent.sql")
	require.NoError(t, err)
	_, err = tx.Exec(string(ddl))
	require.NoError(t, err)
	start := time.Date(2026, 11, 24, 0, 0, 0, 0, time.FixedZone("SGT", 8*3600))
	end := start.Add(24 * time.Hour)
	_, err = tx.Exec(`INSERT INTO usage_logs SELECT n, 1, n::text, $1::timestamptz + interval '1 hour', '/v1/messages', 'claude-cli/2.1.330 (external, cli)' FROM generate_series(1,120) n;
		`, start)
	require.NoError(t, err)
	_, err = tx.Exec(`INSERT INTO usage_logs VALUES
		(123, 2, 'a', $1, '/v1/messages', 'claude-cli/2.1.320'),
		(124, 2, 'a', $1, '/v1/messages', 'claude-cli/2.1.331'),
		(125, 3, 'a', $1, '/v1/messages', 'claude-cli/2.1.331'),
		(126, 1, 'junk', $1, '/v1/messages/count_tokens', 'claude-cli/3.1.1'),
		(127, 3, 'junk', $1, '/v1/messages', 'other/3.1.1')`, start)
	require.NoError(t, err)
	sampler := newDashboardAggregationRepositoryWithSQL(tx)
	catalogue := &groupRepository{sql: tx}
	require.NoError(t, sampler.SampleClaudeCodeVersions(ctx, start, end))
	versions, err := catalogue.ListClaudeCodeVersions(ctx)
	require.NoError(t, err)
	require.Len(t, versions, 2)
	require.Equal(t, "2.1.330", versions[0].Version)
	require.Equal(t, 98, versions[0].SampleCount)
	require.Equal(t, 2, versions[1].SampleCount)
	require.Equal(t, 2, versions[1].KeyCount)
	_, err = tx.Exec(`INSERT INTO usage_logs VALUES (128, 4, 'late', $1, '/v1/messages', 'claude-cli/5.1.2')`, start)
	require.NoError(t, err)
	require.NoError(t, sampler.SampleClaudeCodeVersions(ctx, start, end))
	repeated, err := catalogue.ListClaudeCodeVersions(ctx)
	require.NoError(t, err)
	require.Equal(t, versions, repeated)
	require.NoError(t, sampler.SampleClaudeCodeVersions(ctx, end, end.Add(24*time.Hour)))
	emptyDay, err := catalogue.ListClaudeCodeVersions(ctx)
	require.NoError(t, err)
	require.Len(t, emptyDay, 2)
	require.Zero(t, emptyDay[0].SampleCount)
	require.Equal(t, "2026-11-25", emptyDay[0].SampleDay)
}
