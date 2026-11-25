package repository

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"sync"
	"testing"
	"time"

	"entgo.io/ent/dialect"
	entsql "entgo.io/ent/dialect/sql"
	dbent "github.com/Wei-Shaw/sub2api/ent"
	"github.com/Wei-Shaw/sub2api/internal/config"
	pkgerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/stretchr/testify/require"
)

func TestManagedAPIKeyCreationPostgres(t *testing.T) {
	dsn := os.Getenv("SUB2API_WORKSPACE_TEST_DSN")
	if dsn == "" {
		t.Skip("set SUB2API_WORKSPACE_TEST_DSN to an isolated PostgreSQL database")
	}
	db, err := sql.Open("postgres", dsn)
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	require.NoError(t, ApplyMigrations(ctx, db))

	client := dbent.NewClient(dbent.Driver(entsql.OpenDB(dialect.Postgres, db)))
	repo := newAPIKeyRepositoryWithSQL(client, db)
	cfg := &config.Config{}
	cfg.APIKeyCreate.MaxActivePerUser = 10
	svc := service.NewAPIKeyService(repo, NewUserRepository(client, db), NewGroupRepository(client, db), nil, nil, nil, cfg)
	var userID, otherUserID, groupID int64
	stamp := time.Now().UnixNano()
	require.NoError(t, db.QueryRowContext(ctx, "INSERT INTO users (email,password_hash,rpm_limit,concurrency) VALUES ($1,'test',90,12) RETURNING id", fmt.Sprintf("managed-keys-%d@example.test", stamp)).Scan(&userID))
	require.NoError(t, db.QueryRowContext(ctx, "INSERT INTO users (email,password_hash) VALUES ($1,'test') RETURNING id", fmt.Sprintf("managed-other-%d@example.test", stamp)).Scan(&otherUserID))
	require.NoError(t, db.QueryRowContext(ctx, "INSERT INTO groups (name) VALUES ($1) RETURNING id", fmt.Sprintf("managed-keys-%d", stamp)).Scan(&groupID))
	parent := service.CustomerWorkspacePolicy{Limits: service.CustomerWorkspaceLimits{TPM: 60000, FiveHour: 30, Day: 90, Month: 900}}
	require.NoError(t, repo.SaveCustomerWorkspace(ctx, userID, parent, "all"))

	single, err := svc.CreateManagedAPIKeys(ctx, userID, service.ManagedAPIKeyBatch{Count: 1, Template: service.CreateAPIKeyRequest{
		Name: "Named Key", GroupID: &groupID, IPWhitelist: []string{"192.0.2.1"}, Quota: 90,
	}})
	require.NoError(t, err)
	key := single[0]
	_, saved, err := repo.LoadCustomerWorkspace(ctx, userID, key.ID)
	require.NoError(t, err)
	require.Equal(t, &service.CustomerWorkspaceKeyPolicy{Mode: service.CustomerWorkspaceInherit}, saved)
	scopes := service.CustomerWorkspaceScopes(&service.User{RPMLimit: 90, Concurrency: 12}, key.ID, "test", &parent, saved)
	require.Equal(t, []service.CustomerWorkspaceScope{{Name: "customer", Limits: parent.Limits}}, scopes)
	parent.Limits.Day = 120
	require.Equal(t, 120.0, service.CustomerWorkspaceScopes(&service.User{}, key.ID, "test", &parent, saved)[0].Limits.Day)

	batch, err := svc.CreateManagedAPIKeys(ctx, userID, service.ManagedAPIKeyBatch{Count: 3, Template: service.CreateAPIKeyRequest{GroupID: &groupID}})
	require.NoError(t, err)
	require.Len(t, batch, 3)
	require.NotEqual(t, batch[0].Name, batch[1].Name)
	require.NotEqual(t, batch[0].Key, batch[1].Key)
	for _, item := range batch {
		_, policy, err := repo.LoadCustomerWorkspace(ctx, userID, item.ID)
		require.NoError(t, err)
		require.Equal(t, saved, policy)
		require.Zero(t, item.Quota)
		require.Zero(t, item.RateLimit5h)
	}

	custom := service.CustomerWorkspaceKeyPolicy{Mode: service.CustomerWorkspaceManual, Limits: service.CustomerWorkspaceLimits{RPM: 7}, AllowedModels: []string{"example-model"}}
	require.NoError(t, repo.SaveCustomerWorkspaceKey(ctx, userID, key.ID, custom))
	clones, err := svc.CreateManagedAPIKeys(ctx, userID, service.ManagedAPIKeyBatch{SourceIDs: []int64{key.ID, batch[1].ID}})
	require.NoError(t, err)
	require.Len(t, clones, 2)
	clone := clones[0]
	require.Equal(t, key.GroupID, clone.GroupID)
	require.Equal(t, key.IPWhitelist, clone.IPWhitelist)
	require.Equal(t, key.Quota, clone.Quota)
	require.NotEqual(t, key.Key, clone.Key)
	require.Zero(t, clone.QuotaUsed)
	_, copied, err := repo.LoadCustomerWorkspace(ctx, userID, clone.ID)
	require.NoError(t, err)
	require.Equal(t, custom, *copied)
	_, err = svc.CreateManagedAPIKeys(ctx, otherUserID, service.ManagedAPIKeyBatch{SourceIDs: []int64{key.ID}})
	require.ErrorIs(t, err, service.ErrAPIKeyNotFound)
	_, err = svc.CreateManagedAPIKeys(ctx, userID, service.ManagedAPIKeyBatch{Count: 5})
	require.ErrorIs(t, err, service.ErrAPIKeyCountExceeded)

	err = repo.CreateManagedAPIKeys(ctx, userID, []service.ManagedAPIKeyCreation{
		{Key: &service.APIKey{UserID: userID, Key: "managed-rollback-" + fmt.Sprint(stamp), Name: "transaction key"}, Policy: custom},
		{Key: &service.APIKey{UserID: userID, Key: key.Key, Name: "duplicate secret"}, Policy: custom},
	}, 10)
	require.ErrorIs(t, err, service.ErrAPIKeyExists)
	count, err := repo.CountByUserID(ctx, userID)
	require.NoError(t, err)
	require.EqualValues(t, 6, count)
}

func TestCustomerWorkspacePostgres(t *testing.T) {
	dsn := os.Getenv("SUB2API_WORKSPACE_TEST_DSN")
	if dsn == "" {
		t.Skip("set SUB2API_WORKSPACE_TEST_DSN to an isolated PostgreSQL database")
	}
	db, err := sql.Open("postgres", dsn)
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	require.NoError(t, ApplyMigrations(ctx, db))
	var user, account, group, first, second int64
	stamp := time.Now().UnixNano()
	require.NoError(t, db.QueryRowContext(ctx, `INSERT INTO users (email,password_hash,balance) VALUES ($1,'test',100) RETURNING id`, fmt.Sprintf("workspace-%d@example.test", stamp)).Scan(&user))
	require.NoError(t, db.QueryRowContext(ctx, `INSERT INTO accounts (name,platform,type) VALUES ('workspace test','openai','apikey') RETURNING id`).Scan(&account))
	require.NoError(t, db.QueryRowContext(ctx, `INSERT INTO groups (name) VALUES ($1) RETURNING id`, fmt.Sprintf("workspace-%d", stamp)).Scan(&group))
	require.NoError(t, db.QueryRowContext(ctx, `INSERT INTO api_keys (user_id,key,name,group_id,quota) VALUES ($1,$2,'first',$3,100) RETURNING id`, user, fmt.Sprintf("workspace-test-first-%d", stamp), group).Scan(&first))
	require.NoError(t, db.QueryRowContext(ctx, `INSERT INTO api_keys (user_id,key,name,group_id) VALUES ($1,$2,'second',$3) RETURNING id`, user, fmt.Sprintf("workspace-test-second-%d", stamp), group).Scan(&second))
	repo := newAPIKeyRepositoryWithSQL(nil, db)

	t.Run("internal Haiku failover consumes one customer RPM slot", func(t *testing.T) {
		admission := service.CustomerWorkspaceAdmission{
			UserID: user, KeyID: first, Model: "claude-haiku-5-5", Tokens: 20, Cost: 2,
			Scopes: []service.CustomerWorkspaceScope{{Name: "customer", Limits: service.CustomerWorkspaceLimits{RPM: 1, Concurrency: 1}}},
		}
		pending, err := repo.AdmitCustomerWorkspace(ctx, admission)
		require.NoError(t, err)
		require.NoError(t, repo.DiscardCustomerWorkspaceAttempt(ctx, pending))
		require.NoError(t, repo.ReleaseCustomerWorkspace(ctx, pending))
		admission.Model, admission.Tokens, admission.Cost = "claude-haiku-4-5", 12, 1
		retry, err := repo.AdmitCustomerWorkspace(ctx, admission)
		require.NoError(t, err)
		require.NotEqual(t, pending, retry)
		meters, err := repo.CustomerWorkspaceMeters(ctx, user, admission.Scopes)
		require.NoError(t, err)
		require.EqualValues(t, 1, meters[0].Used.RPM)
		require.EqualValues(t, 12, meters[0].Used.TPM)
		require.EqualValues(t, 1, meters[0].Used.FiveHour)

		require.NoError(t, repo.ReleaseCustomerWorkspace(ctx, retry))
		require.NoError(t, repo.DiscardCustomerWorkspaceAttempt(ctx, retry))
		meters, err = repo.CustomerWorkspaceMeters(ctx, user, admission.Scopes)
		require.NoError(t, err)
		require.EqualValues(t, 1, meters[0].Used.RPM)
		require.Zero(t, meters[0].Used.Concurrency)
		require.Zero(t, meters[0].Used.FiveHour)
	})

	discount := .5
	policy := service.CustomerWorkspacePolicy{
		Limits: service.CustomerWorkspaceLimits{Day: 6},
		Models: map[string]service.CustomerWorkspaceRule{"sonnet": {Limits: service.CustomerWorkspaceLimits{Concurrency: 1, Day: 6}, Discount: &discount}},
	}
	require.NoError(t, repo.SaveCustomerWorkspace(ctx, user, policy, "all"))
	require.NoError(t, repo.SaveCustomerWorkspace(ctx, user, service.CustomerWorkspacePolicy{AllowedModels: []string{"sonnet"}}, "access"))
	require.NoError(t, repo.SaveCustomerWorkspaceKey(ctx, user, second, service.CustomerWorkspaceKeyPolicy{Mode: "ratio", Ratio: .2}))
	p, k, err := repo.LoadCustomerWorkspace(ctx, user, second)
	require.NoError(t, err)
	require.Equal(t, .2, k.Ratio)
	require.Equal(t, discount, *p.DiscountFor("sonnet"))
	require.Equal(t, []string{"sonnet"}, p.AllowedModels)
	require.ErrorIs(t, repo.SaveCustomerWorkspaceKey(ctx, user+1, first, *k), service.ErrAPIKeyNotFound)
	owner := &service.User{ID: user, Concurrency: 10, RPMLimit: 100}
	admit := func(key int64, cost float64, kp *service.CustomerWorkspaceKeyPolicy) (int64, error) {
		return repo.AdmitCustomerWorkspace(ctx, service.CustomerWorkspaceAdmission{
			UserID: user, KeyID: key, Model: "sonnet", Tokens: 200, Cost: cost,
			Scopes: service.CustomerWorkspaceScopes(owner, key, "sonnet", p, kp),
		})
	}

	// Two app connections compete for the same customer/model slot via different keys.
	type attempt struct {
		key, id int64
		err     error
	}
	results := make(chan attempt, 2)
	var wg sync.WaitGroup
	for _, key := range []int64{first, second} {
		wg.Add(1)
		go func(key int64) { defer wg.Done(); id, err := admit(key, 1, nil); results <- attempt{key, id, err} }(key)
	}
	wg.Wait()
	close(results)
	var acquired attempt
	var denied int
	for a := range results {
		if a.err == nil {
			acquired = a
		} else {
			require.Equal(t, "CUSTOMER_WORKSPACE_LIMIT", pkgerrors.Reason(a.err), a.err)
			require.Contains(t, a.err.Error(), "concurrency")
			denied++
		}
	}
	require.Equal(t, 1, denied)
	require.Positive(t, acquired.id)
	require.NoError(t, repo.ReleaseCustomerWorkspace(ctx, acquired.id))

	reservation, err := admit(first, 5, nil)
	require.NoError(t, err)
	reqID := fmt.Sprintf("workspace-request-%d", stamp)
	billing := NewUsageBillingRepository(nil, db)
	cmd := &service.UsageBillingCommand{
		RequestID: reqID, UserID: user, APIKeyID: first, AccountID: account, Model: "sonnet",
		BalanceCost: 2.5, APIKeyQuotaCost: 5, WorkspaceBaseCost: 5, WorkspaceDiscount: &discount, WorkspaceReservationID: reservation,
		InputTokens: 40, OutputTokens: 20, CacheCreationTokens: 80, CacheReadTokens: 1200,
		WorkspaceUsageLog: &service.UsageLog{
			RequestID: reqID, UserID: user, APIKeyID: first, AccountID: account, GroupID: &group,
			Model: "sonnet", RequestedModel: "sonnet", InputTokens: 40, OutputTokens: 20,
			CacheCreationTokens: 80, CacheReadTokens: 1200, ActualCost: 5, TotalCost: 5, RateMultiplier: 1,
		},
	}
	res, err := billing.Apply(ctx, cmd)
	require.NoError(t, err)
	require.True(t, res.Applied)
	require.Equal(t, 97.5, *res.NewBalance)
	res, err = billing.Apply(ctx, cmd)
	require.NoError(t, err)
	require.False(t, res.Applied)

	usage := newUsageLogRepositoryWithSQL(nil, db)
	byUser, err := usage.GetBatchUserUsageStats(ctx, []int64{user}, time.Time{}, time.Time{})
	require.NoError(t, err)
	require.Equal(t, 2.5, byUser[user].TotalActualCost)
	byGroup, err := usage.GetStatsWithFilters(ctx, UsageLogFilters{GroupID: group})
	require.NoError(t, err)
	require.Equal(t, float64(5), byGroup.TotalActualCost)
	userStats, err := usage.GetStatsWithFilters(ctx, UsageLogFilters{UserID: user})
	require.NoError(t, err)
	require.Equal(t, 2.5, userStats.TotalActualCost)

	var quota, base float64
	require.NoError(t, db.QueryRowContext(ctx, `SELECT quota_used FROM api_keys WHERE id=$1`, first).Scan(&quota))
	require.NoError(t, db.QueryRowContext(ctx, `SELECT actual_cost FROM usage_logs WHERE api_key_id=$1 AND request_id=$2`, first, reqID).Scan(&base))
	require.Equal(t, float64(5), quota)
	require.Equal(t, float64(5), base)

	_, err = admit(second, 1.1, nil)
	require.Equal(t, "CUSTOMER_WORKSPACE_LIMIT", pkgerrors.Reason(err))
	require.Contains(t, err.Error(), "daily spend")
	_, err = admit(second, 1.3, k)
	require.Equal(t, "CUSTOMER_WORKSPACE_LIMIT", pkgerrors.Reason(err))
	now := time.Now()
	summary, err := repo.ReadCustomerWorkspaceBilling(ctx, user, 0, now.Add(-time.Hour), now.Add(time.Hour), 20, 0, true)
	require.NoError(t, err)
	require.Equal(t, int64(1), summary.Total)
	require.Len(t, summary.ByKey, 1)
	require.Equal(t, int64(80), summary.ByKey[0].CacheCreationTokens)
	require.Equal(t, int64(1200), summary.ByKey[0].CacheReadTokens)
	require.Equal(t, userStats.TotalTokens, summary.ByKey[0].InputTokens+summary.ByKey[0].OutputTokens+
		summary.ByKey[0].CacheCreationTokens+summary.ByKey[0].CacheReadTokens)
	require.Equal(t, 2.5, summary.ByKey[0].Charged)
	details, err := repo.ReadCustomerWorkspaceBilling(ctx, user, first, now.Add(-time.Hour), now.Add(time.Hour), 20, 0, false)
	require.NoError(t, err)
	require.Len(t, details.Rows, 1)
	require.Equal(t, summary.ByKey[0].CacheCreationTokens, details.Rows[0].CacheCreationTokens)
	require.Equal(t, summary.ByKey[0].CacheReadTokens, details.Rows[0].CacheReadTokens)
	require.Equal(t, float64(5), details.Rows[0].BaseCost)
	require.Equal(t, 2.5, details.Rows[0].Charged)
	require.Equal(t, .5, *details.Rows[0].Discount)

	spendingNow := newWorkspaceWindows(now).day.Add(3 * time.Hour)
	for _, entry := range []struct {
		offset time.Duration
		cost   float64
	}{{-time.Hour, 1}, {-5 * time.Hour, 2}, {-30 * time.Hour, 4}, {-8 * 24 * time.Hour, 8}, {time.Minute, 16}} {
		_, err := db.ExecContext(ctx, `INSERT INTO usage_logs
			(user_id, api_key_id, account_id, request_id, model, actual_cost, created_at)
			VALUES ($1,$2,$3,$4,'sonnet',$5,$6)`, user, second, account,
			fmt.Sprintf("workspace-uncapped-%d-%v", stamp, entry.cost), entry.cost, spendingNow.Add(entry.offset))
		require.NoError(t, err)
	}
	spending, err := repo.ReadManagedAPIKeySpending(ctx, user, []int64{first}, nil, now)
	require.NoError(t, err)
	var today float64
	if !details.Rows[0].CreatedAt.Before(newWorkspaceWindows(now).day) {
		today = 2.5
	}
	require.Equal(t, service.ManagedAPIKeySpending{FiveHour: 2.5, OneDay: 2.5, Today: today, SevenDay: 2.5}, spending[first])
	spending, err = repo.ReadManagedAPIKeySpending(ctx, user, []int64{second}, []int64{second}, spendingNow)
	require.NoError(t, err)
	require.Equal(t, service.ManagedAPIKeySpending{FiveHour: 1, OneDay: 3, Today: 1, SevenDay: 7, Total: 15}, spending[second])
	spending, err = repo.ReadManagedAPIKeySpending(ctx, -1, []int64{first, second}, []int64{second}, spendingNow)
	require.NoError(t, err)
	require.Empty(t, spending)
}
