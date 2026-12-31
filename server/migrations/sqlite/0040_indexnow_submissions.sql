-- IndexNow submission ledger (M7): durable record of every URL queued or
-- submitted, with retry scheduling and a terminal failure state.
-- Additive only; no existing table changes.

CREATE TABLE indexnow_submissions (
  id               INTEGER PRIMARY KEY AUTOINCREMENT,
  url_hash         CHAR(64) NOT NULL,
  url              VARCHAR(512) NOT NULL,
  status           VARCHAR(16) NOT NULL,
  attempts         INTEGER NOT NULL DEFAULT 0,
  last_http_status INTEGER NOT NULL DEFAULT 0,
  last_error       VARCHAR(255) NOT NULL DEFAULT '',
  next_attempt_at  DATETIME NULL,
  created_at       DATETIME NOT NULL,
  updated_at       DATETIME NOT NULL
);
CREATE UNIQUE INDEX uq_indexnow_submissions_url_hash ON indexnow_submissions (url_hash);
CREATE INDEX idx_indexnow_submissions_status_next ON indexnow_submissions (status, next_attempt_at);
