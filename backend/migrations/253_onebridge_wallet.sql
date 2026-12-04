-- One CNY service credit contains 100,000,000 units. No legacy balance is
-- interpreted or moved by startup migrations.
CREATE TABLE ob_wallets (
    user_id BIGINT PRIMARY KEY REFERENCES users(id) ON DELETE RESTRICT,
    available_paid BIGINT NOT NULL DEFAULT 0 CHECK (available_paid >= 0),
    available_grant BIGINT NOT NULL DEFAULT 0 CHECK (available_grant >= 0),
    held_paid BIGINT NOT NULL DEFAULT 0 CHECK (held_paid >= 0),
    held_grant BIGINT NOT NULL DEFAULT 0 CHECK (held_grant >= 0),
    CHECK (available_paid::numeric + available_grant + held_paid + held_grant <= 9223372036854775807)
);

CREATE FUNCTION ob_reject_mutation() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    RAISE EXCEPTION 'OneBridge historical records are append-only' USING ERRCODE = '55000';
END;
$$;

CREATE TABLE ob_tariff_versions (
    version TEXT PRIMARY KEY CHECK (length(version) > 0),
    group_id BIGINT NOT NULL REFERENCES groups(id) ON DELETE RESTRICT,
    tool TEXT NOT NULL CHECK (tool IN ('claude_code','codex_cli')),
    protocol TEXT NOT NULL CHECK ((tool,protocol) IN (('claude_code','messages'),('codex_cli','responses'))),
    model TEXT NOT NULL CHECK (length(model) > 0),
    purchase_unit TEXT NOT NULL,
    source_quote JSONB NOT NULL CHECK (jsonb_typeof(source_quote) = 'object'),
    exchange_rate NUMERIC NOT NULL CHECK (exchange_rate > 0 AND exchange_rate < 'Infinity'::numeric),
    multiplier NUMERIC NOT NULL CHECK (multiplier > 0 AND multiplier < 'Infinity'::numeric),
    retail_bands JSONB NOT NULL CHECK (jsonb_typeof(retail_bands) = 'array' AND jsonb_array_length(retail_bands) > 0),
    rules JSONB NOT NULL CHECK (jsonb_typeof(rules) = 'object'),
    effective_at TIMESTAMPTZ NOT NULL
);
CREATE TRIGGER ob_tariff_immutable BEFORE UPDATE OR DELETE OR TRUNCATE ON ob_tariff_versions
    FOR EACH STATEMENT EXECUTE FUNCTION ob_reject_mutation();

CREATE TABLE ob_reservations (
    id UUID PRIMARY KEY,
    user_id BIGINT NOT NULL REFERENCES ob_wallets(user_id),
    request_id TEXT NOT NULL,
    fingerprint BYTEA NOT NULL CHECK (octet_length(fingerprint) = 32),
    tariff_version TEXT NOT NULL REFERENCES ob_tariff_versions(version),
    output_cap BIGINT NOT NULL CHECK (output_cap > 0),
    held_paid BIGINT NOT NULL CHECK (held_paid >= 0),
    held_grant BIGINT NOT NULL CHECK (held_grant >= 0),
    state TEXT NOT NULL CHECK (state IN ('reserved','dispatching','pending_evidence','settled','released')),
    attempt_id UUID UNIQUE,
    captured_units BIGINT CHECK (captured_units >= 0 AND captured_units <= held_paid::numeric + held_grant),
    receipt_ref TEXT,
    -- Nullable observations distinguish missing data from measured zero.
    input_tokens BIGINT CHECK (input_tokens >= 0),
    output_tokens BIGINT CHECK (output_tokens >= 0),
    cache_read_tokens BIGINT CHECK (cache_read_tokens >= 0),
    cache_creation_tokens BIGINT CHECK (cache_creation_tokens >= 0),
    ttft_ms BIGINT CHECK (ttft_ms >= 0),
    cache_difference_units BIGINT,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    deadline TIMESTAMPTZ NOT NULL,
    settled_at TIMESTAMPTZ,
    UNIQUE (user_id, request_id),
    UNIQUE (user_id, id),
    CHECK (held_paid::numeric + held_grant BETWEEN 1 AND 9223372036854775807),
    CHECK ((state IN ('settled','released')) = (settled_at IS NOT NULL)),
    CHECK ((state IN ('settled','released')) = (captured_units IS NOT NULL)),
    CHECK (state <> 'released' OR captured_units = 0),
    CHECK (state NOT IN ('dispatching','pending_evidence','settled') OR attempt_id IS NOT NULL)
);
CREATE INDEX ob_open_by_user ON ob_reservations(user_id, deadline)
    WHERE state IN ('reserved','dispatching','pending_evidence');
CREATE INDEX ob_reconciliation_due ON ob_reservations(deadline)
    WHERE state IN ('reserved','dispatching','pending_evidence');

CREATE TABLE ob_wallet_entries (
    id BIGSERIAL PRIMARY KEY,
    user_id BIGINT NOT NULL REFERENCES ob_wallets(user_id),
    operation_id TEXT NOT NULL,
    kind TEXT NOT NULL CHECK (kind IN ('opening','reserve','settle','release','topup','trial','refund','adjustment')),
    reservation_id UUID,
    original_entry_id BIGINT,
    available_paid_delta BIGINT NOT NULL DEFAULT 0,
    available_grant_delta BIGINT NOT NULL DEFAULT 0,
    held_paid_delta BIGINT NOT NULL DEFAULT 0,
    held_grant_delta BIGINT NOT NULL DEFAULT 0,
    occurred_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    UNIQUE (user_id, operation_id),
    UNIQUE (user_id, id),
    FOREIGN KEY (user_id, reservation_id) REFERENCES ob_reservations(user_id,id),
    FOREIGN KEY (user_id, original_entry_id) REFERENCES ob_wallet_entries(user_id,id),
    CHECK ((kind IN ('reserve','settle','release')) = (reservation_id IS NOT NULL))
);
CREATE UNIQUE INDEX ob_reservation_one_hold ON ob_wallet_entries(reservation_id) WHERE kind = 'reserve';
CREATE UNIQUE INDEX ob_reservation_one_terminal ON ob_wallet_entries(reservation_id) WHERE kind IN ('settle','release');
CREATE TRIGGER ob_entries_immutable BEFORE UPDATE OR DELETE OR TRUNCATE ON ob_wallet_entries
    FOR EACH STATEMENT EXECUTE FUNCTION ob_reject_mutation();

-- All four balance buckets change with the ledger insertion, including
-- rollback on insufficient funds or on overflow. Other users have their own row.
CREATE FUNCTION ob_project_entry() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    UPDATE ob_wallets SET available_paid = available_paid + NEW.available_paid_delta,
        available_grant = available_grant + NEW.available_grant_delta,
        held_paid = held_paid + NEW.held_paid_delta, held_grant = held_grant + NEW.held_grant_delta
        WHERE user_id = NEW.user_id;
    RETURN NULL;
END;
$$;
CREATE TRIGGER ob_update_projection AFTER INSERT ON ob_wallet_entries
    FOR EACH ROW EXECUTE FUNCTION ob_project_entry();
