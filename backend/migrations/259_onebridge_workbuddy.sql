-- No route or price is implicitly published. Existing versions stay immutable.
ALTER TABLE ob_device_bindings DROP CONSTRAINT ob_device_bindings_tool_check,
    ADD CONSTRAINT ob_device_bindings_tool_check CHECK (tool IN ('claude_code','codex_cli','workbuddy'));

-- PostgreSQL names multi-column inline checks differently across table definitions.
-- Resolve the original tool/protocol constraint by its referenced columns.
DO $$
DECLARE pair_name name;
BEGIN
    SELECT c.conname INTO STRICT pair_name FROM pg_constraint c
    WHERE c.conrelid = 'ob_tariff_versions'::regclass AND c.contype = 'c'
      AND (SELECT array_agg(a.attname::text ORDER BY a.attname)
           FROM pg_attribute a WHERE a.attrelid=c.conrelid AND a.attnum=ANY(c.conkey))
          = ARRAY['protocol','tool'];
    EXECUTE format('ALTER TABLE ob_tariff_versions DROP CONSTRAINT %I',pair_name);
END $$;
ALTER TABLE ob_tariff_versions DROP CONSTRAINT ob_tariff_versions_tool_check,
    ADD CONSTRAINT ob_tariff_versions_tool_check CHECK (tool IN ('claude_code','codex_cli','workbuddy')),
    ADD CONSTRAINT ob_tariff_versions_tool_protocol_check CHECK (
        (tool,protocol) IN (('claude_code','messages'),('codex_cli','responses'),('workbuddy','responses'))
    );
