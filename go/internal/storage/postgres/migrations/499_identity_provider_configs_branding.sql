-- Operator-configurable login-button branding for DB-backed identity
-- providers (#12774, epic #12773). Both columns are nullable and additive: a
-- NULL display_label falls back to the generic protocol label ("Single
-- sign-on (OIDC)" / "Single sign-on (SAML)" / "GitHub") and a NULL
-- brand_preset falls back to the protocol icon, so every pre-existing row and
-- every env-file provider keeps its current pre-auth rendering.
--
-- display_label is operator-chosen free text shown on the pre-auth login page.
-- The admin write path trims it, rejects control characters and angle
-- brackets, and caps it at 64 characters; the CHECK below is the last-resort
-- bound for rows written by any other path. brand_preset is a closed set of
-- icon selectors, never a domain, issuer, or organisation name.
--
-- CHECK constraints are declared inline on ADD COLUMN IF NOT EXISTS because
-- PostgreSQL has no ADD CONSTRAINT IF NOT EXISTS; this keeps the migration
-- idempotent when it replays.
ALTER TABLE identity_provider_configs
    ADD COLUMN IF NOT EXISTS display_label TEXT NULL
        CHECK (display_label IS NULL OR char_length(display_label) BETWEEN 1 AND 64);

ALTER TABLE identity_provider_configs
    ADD COLUMN IF NOT EXISTS brand_preset TEXT NULL
        CHECK (brand_preset IS NULL OR brand_preset IN ('github', 'okta', 'oidc', 'saml'));
