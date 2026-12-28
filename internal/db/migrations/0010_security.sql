-- When the identity provider last vouched for a person: a completed sign-in or a successful session check.
-- Personal access tokens stop working when it is older than MUSTER_TOKEN_REQUIRES_LOGIN_WITHIN.
ALTER TABLE users ADD COLUMN IF NOT EXISTS idp_checked_at timestamptz;
UPDATE users SET idp_checked_at=now() WHERE auth_source='oidc' AND idp_checked_at IS NULL;

-- Audit entries are append-only. Only the retention job may delete, only old entries, and nobody may truncate.
-- This stops accidents and injected SQL. It does not stop the owner of the table, who can drop the trigger; see docs/SECURITY.md.
CREATE OR REPLACE FUNCTION audit_guard() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
  IF TG_OP = 'DELETE' AND current_setting('muster.audit_retention', true) = 'on' AND OLD.at < now() - interval '89 days' THEN
    RETURN OLD;
  END IF;
  RAISE EXCEPTION 'audit_log is append-only';
END $$;
CREATE TRIGGER audit_no_delete BEFORE DELETE ON audit_log FOR EACH ROW EXECUTE FUNCTION audit_guard();
CREATE TRIGGER audit_no_truncate BEFORE TRUNCATE ON audit_log FOR EACH STATEMENT EXECUTE FUNCTION audit_guard();
