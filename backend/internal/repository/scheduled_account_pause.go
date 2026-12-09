package repository

import (
	"context"
	"database/sql"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/service"
)

// ApplyScheduledAccountPause fences stale results against the claimed plan slot,
// changes the entire account's schedulable flag, and publishes the change atomically.
// Multiple test plans may own a pause; a successful plan releases only its own hold.
func (r *accountRepository) ApplyScheduledAccountPause(ctx context.Context, planID, revision int64, next time.Time, passed bool) error {
	rows, err := r.sql.QueryContext(ctx, `
		WITH plan AS MATERIALIZED (
			SELECT id, account_id, quality_revision, quality_expected, account_pause_failures, account_auto_resume
			FROM scheduled_test_plans
			WHERE id = $1 AND quality_revision = $2 AND next_run_at = $3
				AND enabled AND account_pause_failures > 0
			FOR UPDATE
		), changed AS (
			UPDATE accounts a
			SET schedulable = CASE WHEN $4::boolean
					THEN (a.scheduled_test_pause_owners - p.id::text) = '{}'::jsonb
					ELSE false END,
				scheduled_test_pause_owners = CASE WHEN $4::boolean
					THEN a.scheduled_test_pause_owners - p.id::text
					ELSE a.scheduled_test_pause_owners || jsonb_build_object(p.id::text, true) END,
				updated_at = NOW()
			FROM plan p
			WHERE a.id = p.account_id AND a.deleted_at IS NULL AND a.platform = 'openai'
				AND (
					($4::boolean AND p.account_auto_resume AND a.status = 'active'
						AND NOT a.schedulable AND a.scheduled_test_pause_owners ? p.id::text
						AND (NOT a.auto_pause_on_expired OR a.expires_at IS NULL OR a.expires_at > NOW()))
					OR
					(NOT $4::boolean AND (a.schedulable OR a.scheduled_test_pause_owners <> '{}'::jsonb)
						AND NOT (a.scheduled_test_pause_owners ? p.id::text)
						AND (
							SELECT count(*) FROM (
								SELECT status, quality_verdict, row_number() OVER (ORDER BY id DESC) AS rn
								FROM scheduled_test_results
								WHERE plan_id = p.id AND quality_revision = p.quality_revision AND status <> 'skipped'
								ORDER BY id DESC LIMIT 8
							) recent WHERE rn <= p.account_pause_failures
								AND (status <> 'success' OR (p.quality_expected <> '' AND quality_verdict <> 'pass'))
						) = p.account_pause_failures)
				)
			RETURNING a.id
		), notified AS (
			INSERT INTO scheduler_outbox (event_type, account_id, group_id, payload)
			SELECT $5, id, NULL, NULL FROM changed RETURNING account_id
		)
		SELECT COALESCE((SELECT account_id FROM notified), 0)
	`, planID, revision, next, passed, service.SchedulerOutboxEventAccountChanged)
	if err != nil {
		return err
	}
	defer func() { _ = rows.Close() }()
	if !rows.Next() {
		if err := rows.Err(); err != nil {
			return err
		}
		return sql.ErrNoRows
	}
	var accountID int64
	if err := rows.Scan(&accountID); err != nil {
		return err
	}
	if err := rows.Close(); err != nil {
		return err
	}
	if accountID > 0 {
		r.syncSchedulerAccountSnapshotDetached(ctx, accountID)
	}
	return nil
}
