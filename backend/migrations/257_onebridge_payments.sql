CREATE TABLE ob_payment_channels (
    method TEXT PRIMARY KEY CHECK (method IN ('wechat_native','alipay_qr')),
    issuer TEXT NOT NULL,
    merchant_ref TEXT NOT NULL,
    provider_instance_id BIGINT NOT NULL,
    enabled BOOLEAN NOT NULL DEFAULT false,
    UNIQUE (issuer,merchant_ref)
);
CREATE TABLE ob_products (
    id TEXT PRIMARY KEY,
    amount_fen BIGINT NOT NULL CHECK (amount_fen > 0),
    paid_units BIGINT NOT NULL CHECK (paid_units > 0),
    grant_units BIGINT NOT NULL DEFAULT 0 CHECK (grant_units >= 0),
    enabled BOOLEAN NOT NULL DEFAULT false,
    CHECK (paid_units::numeric+grant_units <= 9223372036854775807)
);
CREATE TABLE ob_topup_orders (
    id TEXT PRIMARY KEY,
    user_id BIGINT NOT NULL REFERENCES users(id),
    idempotency_key TEXT NOT NULL,
    product_id TEXT NOT NULL REFERENCES ob_products(id),
    method TEXT NOT NULL REFERENCES ob_payment_channels(method),
    issuer TEXT NOT NULL, merchant_ref TEXT NOT NULL, instance_id BIGINT NOT NULL,
    amount_fen BIGINT NOT NULL CHECK (amount_fen > 0),
    paid_units BIGINT NOT NULL CHECK (paid_units > 0),
    grant_units BIGINT NOT NULL CHECK (grant_units >= 0),
    state TEXT NOT NULL CHECK (state IN ('waiting_confirmation','paid_pending_credit','credited','expired','refunded','partially_refunded')),
    trade_id TEXT,
    qr_payload TEXT,
    qr_lease_until TIMESTAMPTZ,
    expires_at TIMESTAMPTZ NOT NULL,
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    UNIQUE (user_id,idempotency_key),
    UNIQUE (issuer,merchant_ref,trade_id)
);
CREATE TABLE ob_payment_events (
    issuer TEXT NOT NULL,event_id TEXT NOT NULL,
    order_id TEXT NOT NULL REFERENCES ob_topup_orders(id),
    payload JSONB NOT NULL,
    received_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    completed_at TIMESTAMPTZ,
    PRIMARY KEY (issuer,event_id)
);
CREATE INDEX ob_payment_pending ON ob_payment_events(received_at) WHERE completed_at IS NULL;
CREATE TABLE ob_payment_nonces (
    key_id TEXT NOT NULL,nonce TEXT NOT NULL,expires_at TIMESTAMPTZ NOT NULL,
    PRIMARY KEY (key_id,nonce)
);
CREATE INDEX ob_nonce_expiry ON ob_payment_nonces(expires_at);
CREATE TABLE ob_refunds (
    id TEXT PRIMARY KEY,order_id TEXT NOT NULL REFERENCES ob_topup_orders(id),
    amount_fen BIGINT NOT NULL CHECK (amount_fen>0),
    paid_units BIGINT NOT NULL CHECK(paid_units>=0),
    state TEXT NOT NULL CHECK (state IN ('reserved','succeeded','failed'))
);
CREATE TABLE ob_trial_campaigns (
    id TEXT PRIMARY KEY,enabled BOOLEAN NOT NULL DEFAULT false,
    daily_budget_units BIGINT NOT NULL CHECK (daily_budget_units>=0),
    starts_at TIMESTAMPTZ NOT NULL,ends_at TIMESTAMPTZ NOT NULL CHECK(ends_at>starts_at)
);
CREATE TABLE ob_trial_eligibility (
    campaign_id TEXT NOT NULL REFERENCES ob_trial_campaigns(id),user_id BIGINT NOT NULL REFERENCES users(id),
    evidence_ref TEXT NOT NULL CHECK(length(evidence_ref)>0),
    PRIMARY KEY(campaign_id,user_id)
);
CREATE TABLE ob_trial_grants (
    id UUID PRIMARY KEY,user_id BIGINT NOT NULL REFERENCES users(id),
    campaign_id TEXT NOT NULL REFERENCES ob_trial_campaigns(id),
    idempotency_key TEXT NOT NULL,
    grant_units BIGINT NOT NULL CHECK(grant_units=300000000),
    granted_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    UNIQUE(user_id,campaign_id),UNIQUE(user_id,idempotency_key)
);
CREATE INDEX ob_trial_spend_by_day ON ob_trial_grants(campaign_id,granted_at);

ALTER TABLE ob_refunds ADD COLUMN next_attempt_at TIMESTAMPTZ NOT NULL DEFAULT now();
ALTER TABLE ob_refunds ADD COLUMN request_accepted BOOLEAN NOT NULL DEFAULT false;
CREATE INDEX ob_refund_pending ON ob_refunds(next_attempt_at) WHERE state='reserved';
ALTER TABLE ob_topup_orders ADD COLUMN last_provider_query_at TIMESTAMPTZ;

CREATE OR REPLACE FUNCTION ob_guard_imported_balance() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    IF (NEW.balance, NEW.frozen_balance) IS DISTINCT FROM (OLD.balance, OLD.frozen_balance)
       AND EXISTS (SELECT 1 FROM ob_wallets WHERE user_id=OLD.id) THEN
        RAISE EXCEPTION 'Use the OneBridge wallet for this account' USING ERRCODE='55000';
    END IF;
    RETURN NEW;
END;
$$;

CREATE FUNCTION ob_guard_legacy_instrument() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    PERFORM id FROM users WHERE id=NEW.user_id FOR UPDATE;
    IF EXISTS(SELECT 1 FROM ob_wallets WHERE user_id=NEW.user_id) THEN
        RAISE EXCEPTION 'Use OneBridge for this account' USING ERRCODE='55000';
    END IF;
    RETURN NEW;
END;
$$;
CREATE TRIGGER ob_stop_legacy_payments BEFORE INSERT ON payment_orders FOR EACH ROW EXECUTE FUNCTION ob_guard_legacy_instrument();
CREATE TRIGGER ob_stop_legacy_keys BEFORE INSERT ON api_keys FOR EACH ROW EXECUTE FUNCTION ob_guard_legacy_instrument();
CREATE TRIGGER ob_stop_legacy_subscriptions BEFORE INSERT ON user_subscriptions FOR EACH ROW EXECUTE FUNCTION ob_guard_legacy_instrument();

-- Remember native credits seen before enrollment, even if consumed in full.
CREATE TABLE ob_legacy_credit_seen (
    user_id BIGINT PRIMARY KEY REFERENCES users(id) ON DELETE CASCADE,
    first_seen_at TIMESTAMPTZ NOT NULL DEFAULT now()
);
INSERT INTO ob_legacy_credit_seen(user_id) SELECT id FROM users WHERE balance>0 OR frozen_balance>0;
CREATE FUNCTION ob_note_legacy_credit() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    IF NEW.balance>0 AND (TG_OP='INSERT' OR NEW.balance>OLD.balance) THEN
        INSERT INTO ob_legacy_credit_seen(user_id) VALUES(NEW.id) ON CONFLICT DO NOTHING;
    END IF;
    RETURN NEW;
END;
$$;
CREATE TRIGGER ob_remember_legacy_credit AFTER INSERT OR UPDATE OF balance ON users FOR EACH ROW EXECUTE FUNCTION ob_note_legacy_credit();

CREATE TABLE ob_customer_refund_requests(
    id UUID PRIMARY KEY, order_id TEXT NOT NULL REFERENCES ob_topup_orders(id),
    amount_fen BIGINT NOT NULL CHECK(amount_fen>0),
    state TEXT NOT NULL CHECK(state IN ('requested','accepted','declined')),
    created_at TIMESTAMPTZ NOT NULL DEFAULT now()
);
CREATE UNIQUE INDEX ob_one_pending_refund_request ON ob_customer_refund_requests(order_id)
    WHERE state='requested';
