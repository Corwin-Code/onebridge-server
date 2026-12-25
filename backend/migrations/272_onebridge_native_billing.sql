-- Device keys can be served by the native gateway, which prices a request from
-- the usage the supplier reports and debits the wallet after the response.
-- Nothing here moves an account to that path: the switch is in configuration,
-- and the two tables at the end start empty.

-- A request is priced after it was served, so its cost can exceed what is left.
-- The shortfall is kept as a negative paid balance: the next top-up fills it
-- first, and a refund cannot be reserved while it lasts. The other three
-- buckets keep their floor at zero.
ALTER TABLE ob_wallets DROP CONSTRAINT ob_wallets_available_paid_check;

ALTER TABLE ob_wallet_entries DROP CONSTRAINT ob_wallet_entries_kind_check;
ALTER TABLE ob_wallet_entries ADD CONSTRAINT ob_wallet_entries_kind_check
    CHECK (kind IN ('opening','reserve','settle','release','topup','trial','refund','adjustment','redemption','usage'));
-- A usage entry only takes spendable funds. It never touches a hold.
ALTER TABLE ob_wallet_entries ADD CONSTRAINT ob_wallet_usage_debits_available
    CHECK (kind <> 'usage' OR (available_paid_delta <= 0 AND available_grant_delta <= 0
        AND held_paid_delta = 0 AND held_grant_delta = 0 AND reservation_id IS NULL));
CREATE INDEX ob_wallet_usage_history ON ob_wallet_entries(user_id, id DESC) WHERE kind = 'usage';

-- Usage is the only entry that may leave the paid bucket in debt. A hold or a
-- refund that would do so fails as it did while the column had its own check.
CREATE OR REPLACE FUNCTION ob_project_entry() RETURNS trigger LANGUAGE plpgsql AS $$
DECLARE
    paid BIGINT;
BEGIN
    UPDATE ob_wallets SET available_paid = available_paid + NEW.available_paid_delta,
        available_grant = available_grant + NEW.available_grant_delta,
        held_paid = held_paid + NEW.held_paid_delta, held_grant = held_grant + NEW.held_grant_delta
        WHERE user_id = NEW.user_id RETURNING available_paid INTO paid;
    IF paid < 0 AND NEW.kind <> 'usage' AND NEW.available_paid_delta < 0 THEN
        RAISE EXCEPTION 'OneBridge wallet entry % would overdraw the paid balance', NEW.kind
            USING ERRCODE = '23514', CONSTRAINT = 'ob_wallets_available_paid_check';
    END IF;
    RETURN NULL;
END;
$$;

-- The native gateway attributes usage to an api_keys row and deduplicates
-- charges by it. Each device binding gets one such row, written by OneBridge in
-- a transaction that raises this flag. The row is not a credential: it is
-- stored disabled, and its secret is random and never returned. Keys an account
-- creates for itself stay blocked.
CREATE FUNCTION ob_guard_legacy_key() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    IF current_setting('onebridge.managed_key', true) = 'on' THEN
        RETURN NEW;
    END IF;
    PERFORM id FROM users WHERE id=NEW.user_id FOR UPDATE;
    IF EXISTS(SELECT 1 FROM ob_wallets WHERE user_id=NEW.user_id) THEN
        RAISE EXCEPTION 'Use OneBridge for this account' USING ERRCODE='55000';
    END IF;
    RETURN NEW;
END;
$$;
DROP TRIGGER ob_stop_legacy_keys ON api_keys;
CREATE TRIGGER ob_stop_legacy_keys BEFORE INSERT ON api_keys FOR EACH ROW EXECUTE FUNCTION ob_guard_legacy_key();

-- The retail group that serves a listed model on the native path. The group's
-- channel carries the price and its multiplier sets the retail level. A model
-- without a row keeps the prepaid path.
CREATE TABLE ob_native_routes (
    model_id TEXT PRIMARY KEY REFERENCES public_pricing_catalog(model_id),
    group_id BIGINT NOT NULL REFERENCES groups(id),
    created_at TIMESTAMPTZ NOT NULL DEFAULT now()
);

-- Accounts whose device keys take the native path. An account without a row
-- keeps the prepaid path. Removing a row moves the account back; charges
-- already made stay valid.
CREATE TABLE ob_native_accounts (
    user_id BIGINT PRIMARY KEY REFERENCES ob_wallets(user_id),
    created_at TIMESTAMPTZ NOT NULL DEFAULT now()
);
