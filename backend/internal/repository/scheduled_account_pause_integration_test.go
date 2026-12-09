//go:build integration

package repository

import (
	"context"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/stretchr/testify/require"
)

func TestScheduledAccountPauseOwnership(t *testing.T) {
	ctx := context.Background()
	tx := testEntTx(t)
	client := tx.Client()
	repo := newAccountRepositoryWithSQL(client, tx, nil)
	account := mustCreateAccount(t, client, &service.Account{
		Name: "scheduled-account-pause", Platform: service.PlatformOpenAI,
		Type: service.AccountTypeAPIKey, Schedulable: true, Status: service.StatusActive,
	})
	next := time.Now().Add(time.Hour).Truncate(time.Microsecond)

	newPlan := func(threshold int) int64 {
		t.Helper()
		rows, err := tx.QueryContext(ctx, `INSERT INTO scheduled_test_plans
			(account_id, model_id, next_run_at, account_pause_failures, account_auto_resume)
			VALUES ($1, 'gpt-5.2', $2, $3, true) RETURNING id`, account.ID, next, threshold)
		require.NoError(t, err)
		defer func() { _ = rows.Close() }()
		require.True(t, rows.Next())
		var id int64
		require.NoError(t, rows.Scan(&id))
		return id
	}
	apply := func(id int64, pass bool) {
		t.Helper()
		status := "failed"
		if pass {
			status = "success"
		}
		_, err := tx.ExecContext(ctx, `INSERT INTO scheduled_test_results
			(plan_id, status, response_text, quality_revision)
			SELECT id, $2, 'text', quality_revision FROM scheduled_test_plans WHERE id = $1`, id, status)
		require.NoError(t, err)
		rows, err := tx.QueryContext(ctx, `SELECT quality_revision FROM scheduled_test_plans WHERE id = $1`, id)
		require.NoError(t, err)
		require.True(t, rows.Next())
		var revision int64
		require.NoError(t, rows.Scan(&revision))
		require.NoError(t, rows.Close())
		require.NoError(t, repo.ApplyScheduledAccountPause(ctx, id, revision, next, pass))
	}
	assertScheduling := func(want bool) {
		t.Helper()
		got, err := repo.GetByID(ctx, account.ID)
		require.NoError(t, err)
		require.Equal(t, want, got.Schedulable)
	}

	first, second := newPlan(2), newPlan(1)
	apply(first, false)
	assertScheduling(true)
	apply(first, true)
	apply(first, false)
	assertScheduling(true)
	apply(first, false)
	assertScheduling(false)
	apply(second, false)
	apply(first, true)
	assertScheduling(false)
	apply(second, true)
	assertScheduling(true)

	apply(second, false)
	assertScheduling(false)
	// Even an explicit false -> false administrative write revokes ownership.
	require.NoError(t, repo.SetSchedulable(ctx, account.ID, false))
	apply(second, true)
	assertScheduling(false)
	require.NoError(t, repo.SetSchedulable(ctx, account.ID, true))
	apply(second, false)
	assertScheduling(false)
	apply(second, true)
	assertScheduling(true)
}
