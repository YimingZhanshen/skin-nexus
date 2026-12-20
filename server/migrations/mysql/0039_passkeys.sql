-- Passkeys / WebAuthn (M6): one row per registered credential plus the
-- short-lived ceremony sessions (registration and discoverable login).
-- Additive only; no existing table changes.

CREATE TABLE user_passkeys (
  id              BIGINT UNSIGNED NOT NULL AUTO_INCREMENT,
  uid             BIGINT UNSIGNED NOT NULL,
  credential_id   VARCHAR(255) COLLATE utf8mb4_bin NOT NULL,
  public_key      TEXT NOT NULL,
  sign_count      BIGINT NOT NULL DEFAULT 0,
  aaguid          VARCHAR(36) NOT NULL DEFAULT '',
  name            VARCHAR(64) NOT NULL DEFAULT '',
  transports      VARCHAR(64) NOT NULL DEFAULT '',
  backup_eligible TINYINT(1) NOT NULL DEFAULT 0,
  backup_state    TINYINT(1) NOT NULL DEFAULT 0,
  created_at      DATETIME(3) NOT NULL,
  last_used_at    DATETIME(3) NULL,
  PRIMARY KEY (id),
  UNIQUE KEY uq_user_passkeys_credential (credential_id),
  KEY idx_user_passkeys_uid (uid)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4;

CREATE TABLE passkey_ceremonies (
  token_hash   CHAR(64) COLLATE utf8mb4_bin NOT NULL,
  uid          BIGINT UNSIGNED NOT NULL DEFAULT 0,
  kind         VARCHAR(16) NOT NULL,
  session_json TEXT NOT NULL,
  expires_at   DATETIME(3) NOT NULL,
  created_at   DATETIME(3) NOT NULL,
  PRIMARY KEY (token_hash),
  KEY idx_passkey_ceremonies_expires (expires_at)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4;
