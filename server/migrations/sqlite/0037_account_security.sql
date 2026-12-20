-- Account security: TOTP two-factor, backup codes, login challenges, session metadata.
-- Additive only; existing password and token flows are untouched when no row exists.

CREATE TABLE user_totp (
  uid            INTEGER PRIMARY KEY,
  secret_enc     TEXT NOT NULL,
  enabled        INT NOT NULL DEFAULT 0,
  last_used_step BIGINT NOT NULL DEFAULT 0,
  created_at     DATETIME NOT NULL DEFAULT (strftime('%Y-%m-%d %H:%M:%f +0000 UTC','now')),
  enabled_at     DATETIME NULL
);

CREATE TABLE user_backup_codes (
  id         INTEGER PRIMARY KEY AUTOINCREMENT,
  uid        INTEGER NOT NULL,
  code_hash  CHAR(64) NOT NULL,
  used_at    DATETIME NULL,
  created_at DATETIME NOT NULL DEFAULT (strftime('%Y-%m-%d %H:%M:%f +0000 UTC','now'))
);
CREATE UNIQUE INDEX uq_user_backup_codes_uid_hash ON user_backup_codes (uid, code_hash);
CREATE INDEX idx_user_backup_codes_uid ON user_backup_codes (uid);

CREATE TABLE login_challenges (
  token_hash CHAR(64) NOT NULL PRIMARY KEY,
  uid        INTEGER NOT NULL,
  purpose    VARCHAR(16) NOT NULL,
  attempts   INT NOT NULL DEFAULT 0,
  expires_at DATETIME NOT NULL,
  created_at DATETIME NOT NULL DEFAULT (strftime('%Y-%m-%d %H:%M:%f +0000 UTC','now'))
);
CREATE INDEX idx_login_challenges_uid ON login_challenges (uid);

ALTER TABLE web_sessions ADD COLUMN ip VARCHAR(45) NOT NULL DEFAULT '';
ALTER TABLE web_sessions ADD COLUMN user_agent VARCHAR(255) NOT NULL DEFAULT '';
ALTER TABLE web_sessions ADD COLUMN last_auth_at DATETIME NULL;
