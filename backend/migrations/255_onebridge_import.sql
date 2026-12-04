CREATE TABLE ob_wallet_imports (
    user_id BIGINT PRIMARY KEY REFERENCES ob_wallets(user_id),
    migration_version TEXT NOT NULL,
    snapshot_hash BYTEA NOT NULL CHECK (octet_length(snapshot_hash) = 32),
    source_currency TEXT NOT NULL CHECK (source_currency IN ('USD','CNY')),
    source_paid NUMERIC NOT NULL CHECK (source_paid >= 0 AND source_paid < 'Infinity'::numeric),
    source_grant NUMERIC NOT NULL CHECK (source_grant >= 0 AND source_grant < 'Infinity'::numeric),
    exchange_rate NUMERIC NOT NULL CHECK (exchange_rate > 0 AND exchange_rate < 'Infinity'::numeric),
    opening_entry_id BIGINT NOT NULL,
    evidence_ref TEXT NOT NULL CHECK (length(evidence_ref) > 0),
    FOREIGN KEY (user_id,opening_entry_id) REFERENCES ob_wallet_entries(user_id,id),
    CHECK (source_currency <> 'CNY' OR exchange_rate = 1)
);
CREATE TRIGGER ob_imports_immutable BEFORE UPDATE OR DELETE OR TRUNCATE ON ob_wallet_imports
    FOR EACH STATEMENT EXECUTE FUNCTION ob_reject_mutation();

-- Old redeem, affiliate and adjustment writers must not recreate a second
-- spendable balance after a successful conversion.
CREATE FUNCTION ob_guard_imported_balance() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    IF (NEW.balance, NEW.frozen_balance) IS DISTINCT FROM (OLD.balance, OLD.frozen_balance)
       AND EXISTS (SELECT 1 FROM ob_wallet_imports WHERE user_id = OLD.id) THEN
        RAISE EXCEPTION 'Use the OneBridge wallet for this account' USING ERRCODE = '55000';
    END IF;
    RETURN NEW;
END;
$$;
CREATE TRIGGER ob_guard_legacy_balance BEFORE UPDATE OF balance,frozen_balance ON users
    FOR EACH ROW EXECUTE FUNCTION ob_guard_imported_balance();
