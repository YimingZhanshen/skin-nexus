-- Passkeys / WebAuthn (M6): one row per registered credential plus the
-- short-lived ceremony sessions (registration and discoverable login).
-- Additive only; no existing table changes.

CREATE TABLE user_passkeys (
  id              INTEGER PRIMARY KEY AUTOINCREMENT,
  uid             INTEGER NOT NULL,
  credential_id   VARCHAR(255) NOT NULL,
  public_key      TEXT NOT NULL,
  sign_count      INTEGER NOT NULL DEFAULT 0,
  aaguid          VARCHAR(36) NOT NULL DEFAULT '',
  name            VARCHAR(64) NOT NULL DEFAULT '',
  transports      VARCHAR(64) NOT NULL DEFAULT '',
  backup_eligible SMALLINT NOT NULL DEFAULT 0,
  backup_state    SMALLINT NOT NULL DEFAULT 0,
  created_at      DATETIME NOT NULL,
  last_used_at    DATETIME NULL
);
CREATE UNIQUE INDEX uq_user_passkeys_credential ON user_passkeys (credential_id);
CREATE INDEX idx_user_passkeys_uid ON user_passkeys (uid);

CREATE TABLE passkey_ceremonies (
  token_hash   CHAR(64) NOT NULL PRIMARY KEY,
  uid          INTEGER NOT NULL DEFAULT 0,
  kind         VARCHAR(16) NOT NULL,
  session_json TEXT NOT NULL,
  expires_at   DATETIME NOT NULL,
  created_at   DATETIME NOT NULL
);
CREATE INDEX idx_passkey_ceremonies_expires ON passkey_ceremonies (expires_at);
