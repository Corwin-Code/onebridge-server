-- OneBridge: what a request of the native path used beyond its tokens.

-- The native gateway charges the wallet from the token totals of the usage the
-- supplier reports. A supplier charges for more than those: for each search it
-- runs, for the time a code execution container is up, for model calls on the
-- side whose tokens are reported apart from the totals, for inference in a
-- region the request chose. The gate lets all of these through, and the retail
-- price is set to cover them.
--
-- One row for each request whose response reported any of them, whichever
-- account sent it. A request that used tokens and nothing else leaves no row.
-- Nothing is charged from a row. The operator reads them next to the bill of
-- the supplier: they show which feature a difference between that bill and
-- the cost recorded in usage_logs comes from, and so which one to keep out at
-- the gate if the difference grows.
--
-- request_id is the request ID of the client. usage_logs holds the same
-- request as 'client:<request_id>', under the key the device is bound to.
--
-- searches counts the web searches the supplier ran, code_runs the code it ran
-- in a container of its own, and other_tools whatever else it ran: web
-- fetches, tools of an MCP server, image generation, file search.
--
-- side_input_tokens and side_output_tokens are the tokens of model calls the
-- supplier made beside the one that answered: a summary of the conversation,
-- an advisor, an attempt on another model that did not answer. The input side
-- counts cache reads and cache writes with it.
--
-- inference_geo is the region of a request that was not served at the global
-- price.
--
-- reported is the usage as the response stated it and its parts counted by
-- type, which is what the numbers above were read from.
CREATE TABLE ob_native_extras (
    id BIGSERIAL PRIMARY KEY,
    user_id BIGINT NOT NULL REFERENCES ob_wallets(user_id),
    request_id TEXT,
    protocol TEXT NOT NULL CHECK (protocol IN ('messages', 'responses')),
    model TEXT NOT NULL,
    searches INTEGER NOT NULL DEFAULT 0 CHECK (searches >= 0),
    code_runs INTEGER NOT NULL DEFAULT 0 CHECK (code_runs >= 0),
    other_tools INTEGER NOT NULL DEFAULT 0 CHECK (other_tools >= 0),
    side_input_tokens BIGINT NOT NULL DEFAULT 0 CHECK (side_input_tokens >= 0),
    side_output_tokens BIGINT NOT NULL DEFAULT 0 CHECK (side_output_tokens >= 0),
    inference_geo TEXT,
    reported JSONB NOT NULL,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now()
);
CREATE INDEX ob_native_extras_time ON ob_native_extras(created_at);
