-- Durable account-wide health-test pause and safe ownership of automatic resumes.
ALTER TABLE scheduled_test_plans
    ADD COLUMN IF NOT EXISTS account_pause_failures integer NOT NULL DEFAULT 0 CHECK (account_pause_failures BETWEEN 0 AND 8),
    ADD COLUMN IF NOT EXISTS account_auto_resume boolean NOT NULL DEFAULT false,
    ADD COLUMN IF NOT EXISTS run_once boolean NOT NULL DEFAULT false,
    ADD COLUMN IF NOT EXISTS running_until timestamptz;

ALTER TABLE accounts
    ADD COLUMN IF NOT EXISTS scheduled_test_pause_owners jsonb NOT NULL DEFAULT '{}'::jsonb;

-- Any other writer of schedulable (including a manual false->false operation)
-- relinquishes test-owned pauses. Only the test policy changes both columns.
CREATE OR REPLACE FUNCTION clear_scheduled_test_pause_ownership() RETURNS trigger
LANGUAGE plpgsql AS $$
BEGIN
    IF OLD.scheduled_test_pause_owners <> '{}'::jsonb
       AND NEW.scheduled_test_pause_owners = OLD.scheduled_test_pause_owners THEN
        NEW.scheduled_test_pause_owners := '{}'::jsonb;
    END IF;
    RETURN NEW;
END;
$$;

DROP TRIGGER IF EXISTS accounts_clear_scheduled_test_pause_ownership ON accounts;
CREATE TRIGGER accounts_clear_scheduled_test_pause_ownership
BEFORE UPDATE OF schedulable ON accounts
FOR EACH ROW EXECUTE FUNCTION clear_scheduled_test_pause_ownership();
