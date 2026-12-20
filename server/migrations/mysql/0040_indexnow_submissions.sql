-- IndexNow submission ledger (M7): durable record of every URL queued or
-- submitted, with retry scheduling and a terminal failure state.
-- Additive only; no existing table changes.

CREATE TABLE indexnow_submissions (
  id               BIGINT UNSIGNED NOT NULL AUTO_INCREMENT,
  url_hash         CHAR(64) COLLATE utf8mb4_bin NOT NULL,
  url              VARCHAR(512) NOT NULL,
  status           VARCHAR(16) NOT NULL,
  attempts         INT NOT NULL DEFAULT 0,
  last_http_status INT NOT NULL DEFAULT 0,
  last_error       VARCHAR(255) NOT NULL DEFAULT '',
  next_attempt_at  DATETIME(3) NULL,
  created_at       DATETIME(3) NOT NULL,
  updated_at       DATETIME(3) NOT NULL,
  PRIMARY KEY (id),
  UNIQUE KEY uq_indexnow_submissions_url_hash (url_hash),
  KEY idx_indexnow_submissions_status_next (status, next_attempt_at)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4;
