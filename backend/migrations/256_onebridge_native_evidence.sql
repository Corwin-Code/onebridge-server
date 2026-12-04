ALTER TABLE ob_reservations ADD COLUMN reported_units BIGINT CHECK (reported_units>=0);
ALTER TABLE ob_reservations ADD COLUMN evidence_anomaly TEXT;

-- Administrative maintenance of unrelated legacy tables can cascade into an
-- empty bridge table. A nonempty audit trail is always protected.
CREATE OR REPLACE FUNCTION ob_reject_mutation() RETURNS trigger LANGUAGE plpgsql AS $$
DECLARE contains_history BOOLEAN;
BEGIN
    IF TG_OP='TRUNCATE' THEN
        EXECUTE format('SELECT EXISTS (SELECT 1 FROM %I.%I)',TG_TABLE_SCHEMA,TG_TABLE_NAME) INTO contains_history;
        IF NOT contains_history THEN RETURN NULL; END IF;
    END IF;
    RAISE EXCEPTION 'OneBridge historical records are append-only' USING ERRCODE='55000';
END;
$$;

CREATE TABLE ob_receipt_discrepancies (
    reservation_id UUID NOT NULL REFERENCES ob_reservations(id),
    reference TEXT NOT NULL, reported_units BIGINT NOT NULL CHECK(reported_units>=0),
    observed_state TEXT NOT NULL, received_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    PRIMARY KEY(reservation_id,reference,reported_units)
);
CREATE TRIGGER ob_discrepancies_immutable BEFORE UPDATE OR DELETE OR TRUNCATE ON ob_receipt_discrepancies
    FOR EACH STATEMENT EXECUTE FUNCTION ob_reject_mutation();
CREATE UNIQUE INDEX ob_supplier_receipt_once ON ob_reservations(tariff_version,receipt_ref) WHERE receipt_ref IS NOT NULL;
