-- OneBridge: accounts that the feature gate of the native path lets through.

-- An ungated account is an internal one that tries features before the gateway
-- charges for them. The gate refuses it nothing, so the supplier may bill more
-- for its requests than its wallet is charged. Nothing here marks an account:
-- the column starts false for every row.
ALTER TABLE ob_native_accounts ADD COLUMN ungated BOOLEAN NOT NULL DEFAULT false;

-- One row for each request of an ungated account that the native gateway
-- served. The wallet was charged from the usage totals, which usage_logs
-- holds. A row here shows what those totals leave out: what the gate would
-- have refused the request for, and what the response said about its usage
-- and about the tools the supplier ran. The rows are what a feature is priced
-- from before it is opened to accounts that pay.
CREATE TABLE ob_native_ungated_requests (
    id BIGSERIAL PRIMARY KEY,
    user_id BIGINT NOT NULL REFERENCES ob_wallets(user_id),
    protocol TEXT NOT NULL CHECK (protocol IN ('messages', 'responses')),
    model TEXT NOT NULL,
    refused TEXT,
    status INTEGER NOT NULL,
    reported JSONB NOT NULL,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now()
);
CREATE INDEX ob_native_ungated_requests_time ON ob_native_ungated_requests(created_at);
