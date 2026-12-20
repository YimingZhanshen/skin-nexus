-- Account security: TOTP two-factor, backup codes, login challenges, session metadata.
-- Additive only; existing password and token flows are untouched when no row exists.

CREATE TABLE user_totp (
  uid            BIGINT UNSIGNED NOT NULL,
  secret_enc     TEXT NOT NULL,
  enabled        TINYINT(1) NOT NULL DEFAULT 0,
  last_used_step BIGINT NOT NULL DEFAULT 0,
  created_at     DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3),
  enabled_at     DATETIME(3) NULL,
  PRIMARY KEY (uid)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4;

CREATE TABLE user_backup_codes (
  id         BIGINT UNSIGNED NOT NULL AUTO_INCREMENT,
  uid        BIGINT UNSIGNED NOT NULL,
  code_hash  CHAR(64) COLLATE utf8mb4_bin NOT NULL,
  used_at    DATETIME(3) NULL,
  created_at DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3),
  PRIMARY KEY (id),
  UNIQUE KEY uq_user_backup_codes_uid_hash (uid, code_hash),
  KEY idx_user_backup_codes_uid (uid)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4;

CREATE TABLE login_challenges (
  token_hash CHAR(64) COLLATE utf8mb4_bin NOT NULL,
  uid        BIGINT UNSIGNED NOT NULL,
  purpose    VARCHAR(16) NOT NULL,
  attempts   INT NOT NULL DEFAULT 0,
  expires_at DATETIME(3) NOT NULL,
  created_at DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3),
  PRIMARY KEY (token_hash),
  KEY idx_login_challenges_uid (uid)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4;

ALTER TABLE web_sessions ADD COLUMN ip VARCHAR(45) NOT NULL DEFAULT '';
ALTER TABLE web_sessions ADD COLUMN user_agent VARCHAR(255) NOT NULL DEFAULT '';
ALTER TABLE web_sessions ADD COLUMN last_auth_at DATETIME(3) NULL;
