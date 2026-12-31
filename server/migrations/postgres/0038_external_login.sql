-- External login providers (M5): bindings between site accounts and
-- third-party subjects, plus short-lived OAuth state/PKCE rows.
-- Additive only; no existing table changes.

CREATE TABLE external_identities (
  id             BIGSERIAL PRIMARY KEY,
  uid            BIGINT NOT NULL,
  plugin         VARCHAR(64) NOT NULL,
  provider       VARCHAR(64) NOT NULL,
  subject        VARCHAR(255) NOT NULL,
  email          VARCHAR(255) NOT NULL DEFAULT '',
  email_verified SMALLINT NOT NULL DEFAULT 0,
  display_name   VARCHAR(128) NOT NULL DEFAULT '',
  created_at     TIMESTAMPTZ NOT NULL,
  last_login_at  TIMESTAMPTZ NULL
);
CREATE UNIQUE INDEX uq_external_identities_subject ON external_identities (plugin, provider, subject);
CREATE INDEX idx_external_identities_uid ON external_identities (uid);

CREATE TABLE external_login_states (
  state_hash   VARCHAR(64) NOT NULL PRIMARY KEY,
  plugin       VARCHAR(64) NOT NULL,
  provider     VARCHAR(64) NOT NULL,
  intent       VARCHAR(8) NOT NULL,
  uid          BIGINT NOT NULL DEFAULT 0,
  verifier_enc TEXT NOT NULL,
  next_path    VARCHAR(512) NOT NULL DEFAULT '',
  expires_at   TIMESTAMPTZ NOT NULL,
  created_at   TIMESTAMPTZ NOT NULL
);
CREATE INDEX idx_external_login_states_expires ON external_login_states (expires_at);
