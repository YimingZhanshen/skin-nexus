-- Passkeys / WebAuthn (M6): one row per registered credential plus the
-- short-lived ceremony sessions (registration and discoverable login).
-- Additive only; no existing table changes.

CREATE TABLE user_passkeys (
  id              BIGSERIAL PRIMARY KEY,
  uid             BIGINT NOT NULL,
  credential_id   VARCHAR(255) NOT NULL,
  public_key      TEXT NOT NULL,
  sign_count      BIGINT NOT NULL DEFAULT 0,
  aaguid          VARCHAR(36) NOT NULL DEFAULT '',
  name            VARCHAR(64) NOT NULL DEFAULT '',
  transports      VARCHAR(64) NOT NULL DEFAULT '',
  backup_eligible SMALLINT NOT NULL DEFAULT 0,
  backup_state    SMALLINT NOT NULL DEFAULT 0,
  created_at      TIMESTAMPTZ NOT NULL,
  last_used_at    TIMESTAMPTZ NULL
);
CREATE UNIQUE INDEX uq_user_passkeys_credential ON user_passkeys (credential_id);
CREATE INDEX idx_user_passkeys_uid ON user_passkeys (uid);

CREATE TABLE passkey_ceremonies (
  token_hash   VARCHAR(64) NOT NULL PRIMARY KEY,
  uid          BIGINT NOT NULL DEFAULT 0,
  kind         VARCHAR(16) NOT NULL,
  session_json TEXT NOT NULL,
  expires_at   TIMESTAMPTZ NOT NULL,
  created_at   TIMESTAMPTZ NOT NULL
);
CREATE INDEX idx_passkey_ceremonies_expires ON passkey_ceremonies (expires_at);
