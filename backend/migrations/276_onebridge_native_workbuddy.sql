-- OneBridge: WorkBuddy on the native path.

-- The native gateway serves the chat completions of WorkBuddy for the models
-- listed in ob_native_routes, and charges the wallet from the usage after the
-- response, as it does for Claude Code and Codex. A model of WorkBuddy that is
-- not listed there stays on the prepaid path.

-- The two tables that keep what a response said name the protocol of the
-- request. chat is the chat completions protocol.
ALTER TABLE ob_native_ungated_requests
    DROP CONSTRAINT ob_native_ungated_requests_protocol_check,
    ADD CONSTRAINT ob_native_ungated_requests_protocol_check CHECK (protocol IN ('messages', 'responses', 'chat'));
ALTER TABLE ob_native_extras
    DROP CONSTRAINT ob_native_extras_protocol_check,
    ADD CONSTRAINT ob_native_extras_protocol_check CHECK (protocol IN ('messages', 'responses', 'chat'));

-- The view of migration 274 lists native usage under the tool of the binding,
-- and knew two tools. A WorkBuddy binding is listed as WorkBuddy now, and a key
-- that is not tied to one tool is listed as WorkBuddy for a request on the chat
-- completions endpoint. Nothing else of the view changes: the columns, their
-- order and their types are those of migration 274.
CREATE OR REPLACE VIEW ob_native_usage AS
SELECT e.id AS entry_id, e.user_id, e.occurred_at, e.request_id,
    CASE WHEN b.tool IN ('claude_code', 'codex_cli', 'workbuddy') THEN b.tool
         WHEN u.inbound_endpoint LIKE '%/messages%' THEN 'claude_code'
         WHEN u.inbound_endpoint LIKE '%/chat/completions%' THEN 'workbuddy'
         WHEN u.inbound_endpoint LIKE '%/responses%' THEN 'codex_cli' END AS tool,
    COALESCE(NULLIF(u.requested_model, ''), u.model) AS model,
    -(e.available_paid_delta + e.available_grant_delta) AS charged_units,
    -e.available_paid_delta AS paid_units,
    u.input_tokens::bigint + u.cache_read_tokens + u.cache_creation_tokens AS input_tokens,
    u.output_tokens::bigint AS output_tokens,
    u.cache_read_tokens::bigint AS cache_read_tokens,
    u.cache_creation_tokens::bigint AS cache_creation_tokens,
    u.first_token_ms::bigint AS ttft_ms,
    CASE WHEN u.id IS NULL THEN NULL
         WHEN u.cache_read_tokens + u.cache_creation_tokens > 0 AND u.input_tokens > 0 AND u.total_cost > 0 THEN round(
            (u.input_cost / u.input_tokens * (u.cache_read_tokens::bigint + u.cache_creation_tokens)
                - u.cache_read_cost - u.cache_creation_cost) * u.actual_cost / u.total_cost * 100000000)::bigint
         ELSE 0
    END AS cache_difference_units,
    round(COALESCE(u.account_stats_cost, u.total_cost) * COALESCE(u.account_rate_multiplier, 1) * 100000000)::bigint AS cost_units
FROM (
    SELECT id, user_id, occurred_at, available_paid_delta, available_grant_delta,
        CASE WHEN operation_id ~ '^usage:[1-9][0-9]{0,17}:.' THEN split_part(operation_id, ':', 2)::bigint END AS api_key_id,
        CASE WHEN operation_id ~ '^usage:[1-9][0-9]{0,17}:.' THEN substr(operation_id, length(split_part(operation_id, ':', 2)) + 8)
             ELSE operation_id END AS request_id
    FROM ob_wallet_entries WHERE kind = 'usage'
) e
LEFT JOIN usage_logs u ON u.api_key_id = e.api_key_id AND u.request_id = e.request_id
LEFT JOIN ob_device_bindings b ON b.api_key_id = e.api_key_id;
