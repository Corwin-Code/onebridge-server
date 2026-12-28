-- A group of its own for some accounts, on the native path.
--
-- ob_native_routes names the retail group every account is served a model
-- from. A row here names another group for the same model: an exclusive one,
-- which is the gateway's own mark for a group that only the accounts it was
-- granted to may use. An account that was granted the group is served the model
-- from it, at the prices of that group. Every other account is served from the
-- retail group as before. A model that has rows here alone is served to the
-- accounts of those groups and to nobody else.
--
-- The grant is the gateway's too: user_allowed_groups, kept from the user page
-- of the admin console. Nothing here says who may use a group.
CREATE TABLE ob_native_exclusive_routes (
    model_id TEXT NOT NULL REFERENCES public_pricing_catalog(model_id),
    group_id BIGINT NOT NULL REFERENCES groups(id),
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    PRIMARY KEY (model_id, group_id)
);
