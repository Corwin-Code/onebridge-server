-- Keep the product identities referenced by orders. Settlement always uses
-- the immutable consideration on the order, never today's storefront price.
UPDATE ob_products SET enabled = false
 WHERE enabled AND amount_fen NOT IN (2500, 5000, 10000, 20000, 50000, 100000);

INSERT INTO ob_products (id, amount_fen, paid_units, enabled)
SELECT 'cny-' || yuan, yuan * 100, yuan::bigint * 100000000, true
FROM (VALUES (25), (50), (100), (200), (500), (1000)) AS tiers(yuan)
WHERE NOT EXISTS (
    SELECT 1 FROM ob_products p WHERE p.amount_fen = yuan * 100 AND p.enabled
)
ON CONFLICT (id) DO UPDATE SET enabled = true
WHERE ob_products.amount_fen = excluded.amount_fen
  AND ob_products.paid_units = excluded.paid_units AND NOT ob_products.enabled;

DO $$
BEGIN
    IF (SELECT count(DISTINCT amount_fen) FROM ob_products WHERE enabled) <> 6 THEN
        RAISE EXCEPTION 'OneBridge product identity conflict';
    END IF;
END $$;

ALTER TABLE ob_invoice_requests
    DROP CONSTRAINT IF EXISTS ob_invoice_requests_requested_net_fen_check,
    ADD CONSTRAINT ob_invoice_requests_requested_net_fen_check CHECK (requested_net_fen >= 20000);

-- Only the viewer's state is stored. Acknowledging or hiding a notice
-- cannot alter the announcement, the publication or another user's inbox.
CREATE TABLE IF NOT EXISTS ob_notification_receipts (
    user_id bigint NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    notice_id text NOT NULL CHECK (length(notice_id) BETWEEN 1 AND 120),
    read_at timestamptz NOT NULL DEFAULT now(),
    hidden_at timestamptz,
    PRIMARY KEY (user_id, notice_id)
);

-- Look up the last credit without scanning the user's full usage history.
CREATE INDEX IF NOT EXISTS ob_notification_last_credit ON ob_wallet_entries(user_id,id DESC)
    WHERE kind IN ('topup','trial','adjustment','redemption') AND (available_paid_delta>0 OR available_grant_delta>0);
