ALTER TABLE users
    ADD COLUMN account_type TEXT NOT NULL DEFAULT 'registered'
        CHECK (account_type IN ('registered', 'demo', 'retired_demo')),
    ADD COLUMN demo_expires_at TIMESTAMPTZ,
    ADD COLUMN demo_idle_expires_at TIMESTAMPTZ,
    ADD COLUMN demo_revoked_at TIMESTAMPTZ,
    ADD CONSTRAINT users_demo_lifecycle_check CHECK (
        (account_type = 'registered' AND demo_expires_at IS NULL AND demo_idle_expires_at IS NULL AND demo_revoked_at IS NULL)
        OR (account_type = 'demo' AND demo_expires_at IS NOT NULL AND demo_idle_expires_at IS NOT NULL)
        OR (account_type = 'retired_demo' AND demo_expires_at IS NULL AND demo_idle_expires_at IS NULL AND demo_revoked_at IS NOT NULL)
    );

CREATE INDEX users_demo_expiry_idx ON users(demo_expires_at, id) WHERE account_type = 'demo';

ALTER TABLE sessions ADD COLUMN last_activity_at TIMESTAMPTZ NOT NULL DEFAULT now();

CREATE TABLE demo_daily_provisions (
    utc_day DATE PRIMARY KEY,
    provisioned_count INTEGER NOT NULL CHECK (provisioned_count >= 0)
);

-- Keep a small tombstone so the exact legacy-account release gate remains
-- idempotent after the normal deleted-account purge removes the user row.
CREATE TABLE retired_shared_demo_accounts (
    user_id UUID PRIMARY KEY,
    retired_at TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE TABLE demo_usage (
    user_id UUID PRIMARY KEY REFERENCES users(id) ON DELETE CASCADE,
    transaction_writes INTEGER NOT NULL DEFAULT 0 CHECK (transaction_writes >= 0),
    category_creations INTEGER NOT NULL DEFAULT 0 CHECK (category_creations >= 0),
    budget_creations INTEGER NOT NULL DEFAULT 0 CHECK (budget_creations >= 0),
    recurring_creations INTEGER NOT NULL DEFAULT 0 CHECK (recurring_creations >= 0),
    occurrence_creations INTEGER NOT NULL DEFAULT 0 CHECK (occurrence_creations >= 0)
);

CREATE TABLE demo_reset_events (
    id BIGSERIAL PRIMARY KEY,
    user_id UUID NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    reset_at TIMESTAMPTZ NOT NULL DEFAULT now()
);
CREATE INDEX demo_reset_events_window_idx ON demo_reset_events(user_id, reset_at DESC);

CREATE TABLE demo_limits (
    singleton BOOLEAN PRIMARY KEY DEFAULT TRUE CHECK (singleton),
    active_accounts INTEGER NOT NULL CHECK (active_accounts > 0),
    daily_provisions INTEGER NOT NULL CHECK (daily_provisions > 0),
    retained_accounts INTEGER NOT NULL CHECK (retained_accounts > 0),
    transaction_writes INTEGER NOT NULL CHECK (transaction_writes > 0),
    category_creations INTEGER NOT NULL CHECK (category_creations > 0),
    budget_creations INTEGER NOT NULL CHECK (budget_creations > 0),
    recurring_creations INTEGER NOT NULL CHECK (recurring_creations > 0),
    occurrence_creations INTEGER NOT NULL CHECK (occurrence_creations > 0),
    reset_per_hour INTEGER NOT NULL CHECK (reset_per_hour > 0)
);
INSERT INTO demo_limits(singleton, active_accounts, daily_provisions, retained_accounts,
    transaction_writes, category_creations, budget_creations, recurring_creations,
    occurrence_creations, reset_per_hour)
VALUES (TRUE, 25, 100, 150, 100, 30, 20, 20, 100, 3);

CREATE FUNCTION enforce_demo_insert_quota() RETURNS trigger LANGUAGE plpgsql AS $$
DECLARE
    owner_type TEXT;
    owner_expires TIMESTAMPTZ;
    owner_idle_expires TIMESTAMPTZ;
    owner_revoked TIMESTAMPTZ;
    used INTEGER;
    limit_value INTEGER;
    counter_column TEXT;
BEGIN
    SELECT account_type, demo_expires_at, demo_idle_expires_at, demo_revoked_at
      INTO owner_type, owner_expires, owner_idle_expires, owner_revoked
      FROM users WHERE id = NEW.user_id FOR UPDATE;
    IF owner_type = 'demo' THEN
        IF owner_expires <= now() OR owner_idle_expires <= now() OR owner_revoked IS NOT NULL THEN
            RAISE EXCEPTION 'demo_expired' USING ERRCODE = 'P0001';
        END IF;
        IF current_setting('pocket_buddy.demo_seed', true) = 'on' THEN
            RETURN NEW;
        END IF;
        INSERT INTO demo_usage(user_id) VALUES (NEW.user_id) ON CONFLICT (user_id) DO NOTHING;
        IF TG_TABLE_NAME = 'transactions' THEN
            counter_column := 'transaction_writes';
        ELSIF TG_TABLE_NAME = 'categories' THEN
            counter_column := 'category_creations';
        ELSIF TG_TABLE_NAME = 'budgets' THEN
            counter_column := 'budget_creations';
        ELSIF TG_TABLE_NAME = 'recurring_transactions' THEN
            counter_column := 'recurring_creations';
        ELSIF TG_TABLE_NAME = 'recurring_occurrences' THEN
            counter_column := 'occurrence_creations';
        ELSE
            RETURN NEW;
        END IF;
        EXECUTE format('SELECT u.%I, l.%I FROM demo_usage u CROSS JOIN demo_limits l WHERE u.user_id = $1 AND l.singleton FOR UPDATE OF u', counter_column, counter_column)
          INTO used, limit_value USING NEW.user_id;
        IF used >= limit_value THEN
            RAISE EXCEPTION USING MESSAGE = 'demo_limit_' || counter_column, ERRCODE = 'P0001';
        END IF;
        EXECUTE format('UPDATE demo_usage SET %I = %I + 1 WHERE user_id = $1', counter_column, counter_column)
          USING NEW.user_id;
    END IF;
    RETURN NEW;
END;
$$;

CREATE TRIGGER demo_transaction_quota BEFORE INSERT ON transactions FOR EACH ROW EXECUTE FUNCTION enforce_demo_insert_quota();
CREATE TRIGGER demo_category_quota BEFORE INSERT ON categories FOR EACH ROW EXECUTE FUNCTION enforce_demo_insert_quota();
CREATE TRIGGER demo_budget_quota BEFORE INSERT ON budgets FOR EACH ROW EXECUTE FUNCTION enforce_demo_insert_quota();
CREATE TRIGGER demo_recurring_quota BEFORE INSERT ON recurring_transactions FOR EACH ROW EXECUTE FUNCTION enforce_demo_insert_quota();
CREATE TRIGGER demo_occurrence_quota BEFORE INSERT ON recurring_occurrences FOR EACH ROW EXECUTE FUNCTION enforce_demo_insert_quota();

CREATE FUNCTION serialize_demo_owner_mutation() RETURNS trigger LANGUAGE plpgsql AS $$
DECLARE owner_id UUID;
BEGIN
    owner_id := COALESCE(NEW.user_id, OLD.user_id);
    PERFORM 1 FROM users WHERE id = owner_id AND account_type = 'demo' FOR UPDATE;
    IF TG_OP = 'DELETE' THEN RETURN OLD; END IF;
    RETURN NEW;
END;
$$;
CREATE TRIGGER demo_transaction_mutation_lock BEFORE UPDATE OR DELETE ON transactions FOR EACH ROW EXECUTE FUNCTION serialize_demo_owner_mutation();
CREATE TRIGGER demo_category_mutation_lock BEFORE UPDATE OR DELETE ON categories FOR EACH ROW EXECUTE FUNCTION serialize_demo_owner_mutation();
CREATE TRIGGER demo_budget_mutation_lock BEFORE UPDATE OR DELETE ON budgets FOR EACH ROW EXECUTE FUNCTION serialize_demo_owner_mutation();
CREATE TRIGGER demo_recurring_mutation_lock BEFORE UPDATE OR DELETE ON recurring_transactions FOR EACH ROW EXECUTE FUNCTION serialize_demo_owner_mutation();
CREATE TRIGGER demo_occurrence_mutation_lock BEFORE UPDATE OR DELETE ON recurring_occurrences FOR EACH ROW EXECUTE FUNCTION serialize_demo_owner_mutation();
