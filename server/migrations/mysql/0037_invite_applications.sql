CREATE TABLE IF NOT EXISTS invite_applications (
  ref VARCHAR(16) PRIMARY KEY,
  source_id VARCHAR(32) NOT NULL,
  request_key VARCHAR(32) NOT NULL,
  body_hash VARCHAR(64) NOT NULL,
  receipt_token_hash VARCHAR(64) NOT NULL,
  display_name VARCHAR(160) NOT NULL,
  email VARCHAR(254) NOT NULL,
  reason TEXT NOT NULL,
  status VARCHAR(12) NOT NULL,
  invitation_id BIGINT NULL,
  public_reason TEXT NOT NULL,
  reviewed_by BIGINT NOT NULL DEFAULT 0,
  reviewed_at BIGINT NOT NULL DEFAULT 0,
  created_at BIGINT NOT NULL,
  expires_at BIGINT NOT NULL,
  scrubbed_at BIGINT NOT NULL DEFAULT 0
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4;
CREATE UNIQUE INDEX uq_invapp_request ON invite_applications (source_id, request_key);
CREATE UNIQUE INDEX uq_invapp_token ON invite_applications (receipt_token_hash);
CREATE UNIQUE INDEX uq_invapp_code ON invite_applications (invitation_id);
CREATE INDEX idx_invapp_expiry ON invite_applications (scrubbed_at, expires_at);
CREATE INDEX idx_invapp_list ON invite_applications (created_at, ref);
CREATE TABLE IF NOT EXISTS invite_nonces (
  nonce VARCHAR(32) PRIMARY KEY,
  expires_at BIGINT NOT NULL
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4;
CREATE INDEX idx_invnonce_expiry ON invite_nonces (expires_at);
