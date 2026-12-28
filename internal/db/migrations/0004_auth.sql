-- Sign-in: what sync added (so it removes only that), logout replay protection, local login lockout.
CREATE TABLE auth_grants (
  user_id uuid NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  kind    text NOT NULL CHECK (kind IN ('claim_role','claim_guest','group_role','team_admin','channel_admin')),
  target  text NOT NULL,
  PRIMARY KEY (user_id, kind, target)
);
CREATE TABLE auth_logout_jti ( jti text PRIMARY KEY, expires_at timestamptz NOT NULL );
CREATE TABLE auth_login_attempts (                       -- keyed by the name typed, whether or not it exists
  username text PRIMARY KEY, failures int NOT NULL, locked_until timestamptz, last_at timestamptz NOT NULL DEFAULT now()
);
ALTER TABLE sessions ADD COLUMN IF NOT EXISTS checking_until timestamptz; -- one pod at a time revalidates a session
CREATE INDEX IF NOT EXISTS oidc_flows_created ON oidc_flows(created_at);
