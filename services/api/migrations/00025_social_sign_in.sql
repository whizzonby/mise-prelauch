-- Sign in with Google and Sign in with Apple (customer accounts only).
--
-- A provider identity is the provider's stable subject id (`sub` in its ID
-- token), never the email address: a Google or Apple account keeps its
-- subject when its email changes. One identity belongs to one user; a user may
-- have several (Google and Apple, or neither). Accounts made through a
-- provider have no password_credentials row until the person sets one with
-- "forgot password".
--
-- Linking rule (owner decision, 28 Nov 2026): when the provider confirms it
-- owns an email address that already has a Mise account, the identity is
-- attached to that account automatically.

-- +goose Up

CREATE TABLE user_identities (
    id            uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    user_id       uuid NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    provider      text NOT NULL CHECK (provider IN ('google', 'apple')),
    subject       text NOT NULL CHECK (char_length(subject) BETWEEN 1 AND 255),
    -- The address the provider reported at the last sign-in, for support only.
    -- Apple may give a private relay address (…@privaterelay.appleid.com).
    email         text CHECK (email IS NULL OR char_length(email) <= 254),
    created_at    timestamptz NOT NULL DEFAULT now(),
    last_used_at  timestamptz NOT NULL DEFAULT now(),

    CONSTRAINT user_identities_provider_subject_key UNIQUE (provider, subject),
    -- One Google and one Apple identity per account.
    CONSTRAINT user_identities_user_provider_key UNIQUE (user_id, provider)
);

-- +goose Down

DROP TABLE user_identities;
