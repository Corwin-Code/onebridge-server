-- Catalogue entries remain unpurchasable until a real payment channel is enabled.
INSERT INTO ob_products (id,amount_fen,paid_units,enabled)
SELECT offer.* FROM (VALUES
    ('cny-20',2000,2000000000,true),
    ('cny-50',5000,5000000000,true),
    ('cny-100',10000,10000000000,true),
    ('cny-200',20000,20000000000,true),
    ('cny-500',50000,50000000000,true),
    ('cny-1000',100000,100000000000,true)) AS offer(id,amount_fen,paid_units,enabled)
WHERE NOT EXISTS (SELECT 1 FROM ob_products p WHERE p.amount_fen=offer.amount_fen)
ON CONFLICT (id) DO NOTHING;

CREATE TABLE ob_invoice_requests (
    order_id TEXT PRIMARY KEY REFERENCES ob_topup_orders(id),
    requested_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    requested_net_fen BIGINT NOT NULL CHECK (requested_net_fen > 50000)
);
-- Only an issuer adapter can supply a real document. An application alone has no file.
CREATE TABLE ob_invoice_documents (
    order_id TEXT PRIMARY KEY REFERENCES ob_invoice_requests(order_id),
    issuer_reference TEXT NOT NULL UNIQUE CHECK (length(issuer_reference)>0),
    issued_at TIMESTAMPTZ NOT NULL,
    document_pdf BYTEA NOT NULL CHECK (octet_length(document_pdf) BETWEEN 5 AND 16777216
        AND substring(document_pdf FROM 1 FOR 5)=decode('255044462d','hex'))
);
CREATE TABLE ob_referral_transfers (
    user_id BIGINT NOT NULL REFERENCES ob_wallets(user_id),
    operation_id TEXT NOT NULL,
    affiliate_entry_id BIGINT NOT NULL UNIQUE,
    wallet_entry_id BIGINT NOT NULL,
    source_amount NUMERIC NOT NULL CHECK (source_amount>0),
    source_currency TEXT NOT NULL CHECK(source_currency IN ('USD','CNY')),
    exchange_rate NUMERIC NOT NULL CHECK(exchange_rate>0),
    credited_units BIGINT NOT NULL CHECK(credited_units>0),
    PRIMARY KEY (user_id,operation_id),
    FOREIGN KEY(user_id,wallet_entry_id) REFERENCES ob_wallet_entries(user_id,id)
);
CREATE TRIGGER ob_referral_transfers_immutable BEFORE UPDATE OR DELETE OR TRUNCATE ON ob_referral_transfers
    FOR EACH STATEMENT EXECUTE FUNCTION ob_reject_mutation();
