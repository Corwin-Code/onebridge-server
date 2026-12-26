-- A request billed by the native gateway leaves two rows: a wallet entry of
-- kind 'usage' with the money, and a usage_logs row with the model and the
-- tokens. The account page, the usage export and the operator report read
-- settled prepaid requests from ob_reservations; this view gives them native
-- usage in the same terms.

-- The operation of a usage entry is 'usage:<api_keys.id>:<request id>', and that
-- is how the entry finds its usage_logs row. An entry written any other way is
-- still listed, without a usage_logs row.
--
-- The gateway writes the usage_logs row a moment after the charge, and the
-- write can fail on its own. The join is therefore an outer one: the charge is
-- listed either way, with the model and the tokens unknown until the row
-- arrives.
--
-- A key that is not tied to one tool is listed under the tool whose protocol
-- the request used, as its prepaid requests are. model is the one the client
-- asked for.
--
-- input_tokens follows the device contract: the whole input, cache reads and
-- cache writes included. usage_logs keeps the three apart.
--
-- cache_difference_units is what the cached part would have cost at the
-- request's own input price, less what it did cost, at the retail level of the
-- charge. A request with no uncached input has no such price to compare with
-- and counts as nothing saved, so one such request does not leave the savings
-- of a whole day or month unknown. Only a charge whose usage_logs row is
-- missing has unknown savings.
--
-- cost_units is the supplier cost the operator dashboard uses: the cost basis
-- of the row times the multiplier of the upstream account that served it.
CREATE VIEW ob_native_usage AS
SELECT e.id AS entry_id, e.user_id, e.occurred_at, e.request_id,
    CASE WHEN b.tool IN ('claude_code', 'codex_cli') THEN b.tool
         WHEN u.inbound_endpoint LIKE '%/messages%' THEN 'claude_code'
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

-- The account page and the reports read usage by account and time. The index
-- of migration 272 is by account and entry.
CREATE INDEX ob_wallet_usage_time ON ob_wallet_entries(user_id, occurred_at DESC) WHERE kind = 'usage';
