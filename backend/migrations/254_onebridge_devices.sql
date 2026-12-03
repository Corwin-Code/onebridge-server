-- Enabling a tested route is an operator action. Empty tables advertise no services.
CREATE TABLE ob_routes (
    tariff_version TEXT PRIMARY KEY REFERENCES ob_tariff_versions(version),
    trial_available BOOLEAN NOT NULL DEFAULT false,
    active_test_allowed BOOLEAN NOT NULL DEFAULT false,
    enabled BOOLEAN NOT NULL DEFAULT false
);
CREATE TABLE ob_device_bindings (
    id UUID PRIMARY KEY,
    user_id BIGINT NOT NULL REFERENCES users(id) ON DELETE RESTRICT,
    installation_id UUID NOT NULL,
    tool TEXT NOT NULL CHECK (tool IN ('claude_code','codex_cli')),
    label TEXT NOT NULL DEFAULT '' CHECK (char_length(label) <= 80),
    key_digest BYTEA NOT NULL UNIQUE CHECK (octet_length(key_digest) = 32),
    api_key_id BIGINT UNIQUE REFERENCES api_keys(id),
    state TEXT NOT NULL CHECK (state IN ('active','revoked','expired')),
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    expires_at TIMESTAMPTZ NOT NULL,
    last_used_at TIMESTAMPTZ,
    revoked_at TIMESTAMPTZ,
    UNIQUE (user_id,id),
    CHECK ((state = 'revoked') = (revoked_at IS NOT NULL))
);
CREATE UNIQUE INDEX ob_active_slot ON ob_device_bindings(user_id,installation_id,tool) WHERE state = 'active';
CREATE INDEX ob_user_devices ON ob_device_bindings(user_id,id);
CREATE TABLE ob_bind_operations (
    user_id BIGINT NOT NULL,
    idempotency_key TEXT NOT NULL,
    fingerprint BYTEA NOT NULL CHECK (octet_length(fingerprint) = 32),
    binding_id UUID NOT NULL,
    sealed_key BYTEA,
    replay_until TIMESTAMPTZ NOT NULL,
    PRIMARY KEY (user_id,idempotency_key),
    FOREIGN KEY (user_id,binding_id) REFERENCES ob_device_bindings(user_id,id)
);
ALTER TABLE ob_reservations ADD COLUMN binding_id UUID;
ALTER TABLE ob_reservations ADD FOREIGN KEY (user_id,binding_id) REFERENCES ob_device_bindings(user_id,id);
