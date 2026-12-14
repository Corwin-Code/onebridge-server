-- Legacy credentials have no recoverable prefix. Never read or unseal old keys.
ALTER TABLE ob_device_bindings ADD COLUMN display_prefix TEXT
    CHECK (display_prefix ~ '^ob_device_[0-9a-f]{6}$');

-- Append-only. Each award snapshots the beneficiary of this particular paid order.
-- Reversals follow that award even if the invitation relationship changes later.
CREATE TABLE ob_commissions (
    id BIGSERIAL PRIMARY KEY,
    user_id BIGINT NOT NULL REFERENCES users(id),
    order_id TEXT REFERENCES ob_topup_orders(id),
    refund_id TEXT UNIQUE REFERENCES ob_refunds(id),
    transfer_operation TEXT,
    wallet_entry_id BIGINT,
    units BIGINT NOT NULL,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    UNIQUE (user_id,transfer_operation),
    FOREIGN KEY (user_id,wallet_entry_id) REFERENCES ob_wallet_entries(user_id,id),
    CHECK (
      (order_id IS NOT NULL AND transfer_operation IS NULL AND wallet_entry_id IS NULL AND
        ((refund_id IS NULL AND units>0) OR (refund_id IS NOT NULL AND units<0))) OR
      (order_id IS NULL AND refund_id IS NULL AND transfer_operation IS NOT NULL AND wallet_entry_id IS NOT NULL AND units<0)
    )
);
CREATE UNIQUE INDEX ob_commissions_order_award ON ob_commissions(order_id) WHERE refund_id IS NULL AND order_id IS NOT NULL;
CREATE INDEX ob_commissions_owner ON ob_commissions(user_id,created_at DESC);
CREATE TRIGGER ob_commissions_immutable BEFORE UPDATE OR DELETE OR TRUNCATE ON ob_commissions
    FOR EACH STATEMENT EXECUTE FUNCTION ob_reject_mutation();


CREATE INDEX ob_reservations_by_binding ON ob_reservations(user_id,binding_id,created_at DESC);
