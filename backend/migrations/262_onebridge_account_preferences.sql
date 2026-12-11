ALTER TABLE ob_device_bindings DROP CONSTRAINT ob_device_bindings_tool_check,
    ADD CONSTRAINT ob_device_bindings_tool_check CHECK (tool IN ('claude_code','codex_cli','workbuddy','universal'));
ALTER TABLE ob_invoice_requests DROP CONSTRAINT ob_invoice_requests_requested_net_fen_check,
    ADD CONSTRAINT ob_invoice_requests_requested_net_fen_check CHECK (requested_net_fen >= 50000);
-- NULL records the system's first publication. Subsequent publications retain their operator.
ALTER TABLE ob_catalog_publications ALTER COLUMN published_by DROP NOT NULL;
CREATE TABLE ob_balance_alert_preferences (
    user_id bigint PRIMARY KEY REFERENCES users(id),
    enabled boolean NOT NULL,
    threshold_fen bigint NOT NULL CHECK (threshold_fen BETWEEN 1 AND 99999999999)
);
CREATE VIEW ob_public_catalog_routes AS
    SELECT r.tariff_version,t.model,t.tool,t.protocol,t.group_id
    FROM ob_routes r JOIN ob_tariff_versions t ON t.version=r.tariff_version
    JOIN groups g ON g.id=t.group_id
    WHERE r.enabled AND NOT g.is_exclusive AND g.status='active' AND g.deleted_at IS NULL
    AND g.subscription_type='standard' AND t.effective_at<=now() AND t.purchase_unit IN('CNY','USD');
