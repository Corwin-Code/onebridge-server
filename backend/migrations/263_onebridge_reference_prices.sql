CREATE TABLE ob_reference_price_publications (
    version bigint PRIMARY KEY CHECK (version > 0),
    published_by bigint NOT NULL REFERENCES users(id),
    published_at timestamptz NOT NULL DEFAULT now(),
    items jsonb NOT NULL CHECK (jsonb_typeof(items) = 'array')
);

CREATE TRIGGER ob_reference_price_publications_immutable
    BEFORE UPDATE OR DELETE OR TRUNCATE ON ob_reference_price_publications
    FOR EACH STATEMENT EXECUTE FUNCTION ob_reject_mutation();
