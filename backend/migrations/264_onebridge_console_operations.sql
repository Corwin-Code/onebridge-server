ALTER TABLE announcements
    ADD COLUMN category text NOT NULL DEFAULT 'service' CHECK (category IN ('service','models','desktop')),
    ADD COLUMN published_at timestamptz;
UPDATE announcements SET published_at = created_at WHERE status='active';
CREATE FUNCTION ob_announcement_publish_time() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    IF NEW.status='active' AND (TG_OP='INSERT' OR OLD.status IS DISTINCT FROM NEW.status) THEN
        NEW.published_at := statement_timestamp();
    END IF;
    RETURN NEW;
END;
$$;
CREATE TRIGGER ob_stamp_announcement BEFORE INSERT OR UPDATE OF status ON announcements
    FOR EACH ROW EXECUTE FUNCTION ob_announcement_publish_time();

-- Legacy balances and registration bonuses keep their original denomination and purpose.
-- Existing balance codes can also be assigned a reviewed CNY face while still unused.
CREATE TABLE ob_console_code_batches (
    id bigserial PRIMARY KEY, operator_id bigint NOT NULL REFERENCES users(id),
    operation_id uuid NOT NULL, request_hash bytea NOT NULL, UNIQUE(operator_id,operation_id)
);
ALTER TABLE redeem_codes ADD COLUMN ob_batch_id bigint REFERENCES ob_console_code_batches(id);
ALTER TABLE promo_codes ADD COLUMN ob_batch_id bigint REFERENCES ob_console_code_batches(id);
ALTER TABLE redeem_codes ADD COLUMN ob_face_fen bigint CHECK (ob_face_fen BETWEEN 1 AND 100000000);
-- Imported codes travel between accounts. Pin their conversion to the instrument itself.
CREATE TABLE ob_redeem_valuations (
    redeem_id bigint PRIMARY KEY REFERENCES redeem_codes(id),
    source_currency text NOT NULL CHECK (source_currency IN ('CNY','USD')),
    source_value numeric NOT NULL CHECK (source_value > 0 AND source_value < 'Infinity'::numeric),
    cny_rate numeric NOT NULL CHECK (cny_rate > 0 AND cny_rate < 'Infinity'::numeric),
    evidence_ref text NOT NULL CHECK (length(trim(evidence_ref)) > 0),
    credited_units bigint GENERATED ALWAYS AS (trunc(source_value * cny_rate * 100000000)::bigint) STORED,
    CHECK (source_currency <> 'CNY' OR cny_rate=1),
    CHECK (credited_units > 0)
);
CREATE FUNCTION ob_adopt_balance_code() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    UPDATE redeem_codes SET type='onebridge_cny'
     WHERE id=NEW.redeem_id AND type='balance' AND status='unused'
       AND value=NEW.source_value AND (expires_at IS NULL OR expires_at>now());
    IF NOT FOUND THEN
        RAISE EXCEPTION 'Code is unavailable for conversion' USING ERRCODE='23514';
    END IF;
    RETURN NEW;
END;
$$;
CREATE TRIGGER ob_adopt_code AFTER INSERT ON ob_redeem_valuations
    FOR EACH ROW EXECUTE FUNCTION ob_adopt_balance_code();
CREATE TRIGGER ob_redeem_valuations_immutable BEFORE UPDATE OR DELETE OR TRUNCATE ON ob_redeem_valuations
    FOR EACH STATEMENT EXECUTE FUNCTION ob_reject_mutation();
ALTER TABLE promo_codes ADD COLUMN ob_discount_bps integer CHECK (ob_discount_bps BETWEEN 1 AND 9999);
ALTER TABLE ob_topup_orders
    ADD COLUMN coupon_id bigint UNIQUE REFERENCES promo_codes(id),
    ADD COLUMN coupon_grant_units bigint NOT NULL DEFAULT 0 CHECK (coupon_grant_units BETWEEN 0 AND grant_units);
ALTER TABLE ob_refunds ADD COLUMN coupon_grant_units bigint NOT NULL DEFAULT 0 CHECK (coupon_grant_units>=0);
ALTER TABLE ob_wallet_entries DROP CONSTRAINT ob_wallet_entries_kind_check;
ALTER TABLE ob_wallet_entries ADD CHECK (kind IN ('opening','reserve','settle','release','topup','trial','refund','adjustment','redemption'));
CREATE INDEX ob_wallet_redemption_history ON ob_wallet_entries(user_id,id DESC) WHERE kind='redemption';
