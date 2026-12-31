-- Account security: TOTP two-factor, backup codes, login challenges, session metadata.
-- Additive only; existing password and token flows are untouched when no row exists.

CREATE TABLE user_totp (
  uid            BIGINT PRIMARY KEY,
  secret_enc     TEXT NOT NULL,
  enabled        SMALLINT NOT NULL DEFAULT 0,
  last_used_step BIGINT NOT NULL DEFAULT 0,
  created_at     TIMESTAMPTZ NOT NULL DEFAULT CURRENT_TIMESTAMP,
  enabled_at     TIMESTAMPTZ NULL
);

CREATE TABLE user_backup_codes (
  id         BIGSERIAL PRIMARY KEY,
  uid        BIGINT NOT NULL,
  code_hash  VARCHAR(64) NOT NULL,
  used_at    TIMESTAMPTZ NULL,
  created_at TIMESTAMPTZ NOT NULL DEFAULT CURRENT_TIMESTAMP
);
CREATE UNIQUE INDEX uq_user_backup_codes_uid_hash ON user_backup_codes (uid, code_hash);
CREATE INDEX idx_user_backup_codes_uid ON user_backup_codes (uid);

CREATE TABLE login_challenges (
  token_hash VARCHAR(64) NOT NULL PRIMARY KEY,
  uid        BIGINT NOT NULL,
  purpose    VARCHAR(16) NOT NULL,
  attempts   INT NOT NULL DEFAULT 0,
  expires_at TIMESTAMPTZ NOT NULL,
  created_at TIMESTAMPTZ NOT NULL DEFAULT CURRENT_TIMESTAMP
);
CREATE INDEX idx_login_challenges_uid ON login_challenges (uid);

ALTER TABLE web_sessions ADD COLUMN ip VARCHAR(45) NOT NULL DEFAULT '';
ALTER TABLE web_sessions ADD COLUMN user_agent VARCHAR(255) NOT NULL DEFAULT '';
ALTER TABLE web_sessions ADD COLUMN last_auth_at TIMESTAMPTZ NULL;
