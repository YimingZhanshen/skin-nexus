-- External login providers (M5): bindings between site accounts and
-- third-party subjects, plus short-lived OAuth state/PKCE rows.
-- Additive only; no existing table changes.

CREATE TABLE external_identities (
  id             BIGINT UNSIGNED NOT NULL AUTO_INCREMENT,
  uid            BIGINT UNSIGNED NOT NULL,
  plugin         VARCHAR(64) NOT NULL,
  provider       VARCHAR(64) NOT NULL,
  subject        VARCHAR(255) COLLATE utf8mb4_bin NOT NULL,
  email          VARCHAR(255) NOT NULL DEFAULT '',
  email_verified TINYINT(1) NOT NULL DEFAULT 0,
  display_name   VARCHAR(128) NOT NULL DEFAULT '',
  created_at     DATETIME(3) NOT NULL,
  last_login_at  DATETIME(3) NULL,
  PRIMARY KEY (id),
  UNIQUE KEY uq_external_identities_subject (plugin, provider, subject),
  KEY idx_external_identities_uid (uid)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4;

CREATE TABLE external_login_states (
  state_hash   CHAR(64) COLLATE utf8mb4_bin NOT NULL,
  plugin       VARCHAR(64) NOT NULL,
  provider     VARCHAR(64) NOT NULL,
  intent       VARCHAR(8) NOT NULL,
  uid          BIGINT UNSIGNED NOT NULL DEFAULT 0,
  verifier_enc TEXT NOT NULL,
  next_path    VARCHAR(512) NOT NULL DEFAULT '',
  expires_at   DATETIME(3) NOT NULL,
  created_at   DATETIME(3) NOT NULL,
  PRIMARY KEY (state_hash),
  KEY idx_external_login_states_expires (expires_at)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4;
