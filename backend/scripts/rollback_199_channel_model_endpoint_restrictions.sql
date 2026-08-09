-- Manual rollback for migration 199. Stop application nodes using endpoint
-- restrictions first. Dropping this column removes configured allowlists.

ALTER TABLE channel_model_pricing
    DROP COLUMN IF EXISTS allowed_endpoints;
