-- What runs where: beside the versions, the image digests, the state, who looks after it and the decision behind it.
-- Every column has a default, so a server that has not been upgraded yet keeps reporting beside this.
ALTER TABLE running_versions
  ADD COLUMN digests text[] NOT NULL DEFAULT '{}',
  ADD COLUMN state text NOT NULL DEFAULT 'unknown',
  ADD COLUMN state_since timestamptz,
  ADD COLUMN healthy_since timestamptz,
  ADD COLUMN changed_at timestamptz NOT NULL DEFAULT now(),  -- when this version or digest was first seen
  ADD COLUMN owner_id uuid REFERENCES users(id),
  ADD COLUMN decision_id uuid;                               -- a message; no foreign key, so that deleting messages costs nothing here
UPDATE running_versions SET changed_at = reported_at;

-- A server from before this migration changes the versions and nothing else. The digest and state it leaves behind belong
-- to the old version, so they are dropped. This server always sets changed_at with the versions.
CREATE FUNCTION running_old_report() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN
  NEW.digests := '{}'; NEW.state := 'unknown'; NEW.state_since := NULL; NEW.healthy_since := NULL; NEW.changed_at := now();
  RETURN NEW;
END $$;
CREATE TRIGGER running_old_report BEFORE UPDATE ON running_versions FOR EACH ROW
  WHEN (NEW.versions IS DISTINCT FROM OLD.versions AND NEW.changed_at IS NOT DISTINCT FROM OLD.changed_at) EXECUTE FUNCTION running_old_report();

CREATE TABLE running_events (                              -- one row per real change, as it stood afterwards
  id bigserial PRIMARY KEY, team_id uuid NOT NULL, environment text NOT NULL, app text NOT NULL,
  at timestamptz NOT NULL, what text NOT NULL,             -- version | state | owner | decision
  versions text[] NOT NULL, digests text[] NOT NULL, state text NOT NULL, owner_id uuid, decision_id uuid, user_id uuid,
  FOREIGN KEY (team_id, environment, app) REFERENCES running_versions ON DELETE CASCADE
);
CREATE INDEX running_events_entry ON running_events(team_id, environment, app, id DESC);
CREATE INDEX running_events_at ON running_events(at);
