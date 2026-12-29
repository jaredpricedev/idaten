-- Playbooks joined to upgrade steps: which run is for which step of which upgrade. Whether a step offers to start a run,
-- or to be marked done after one, is worked out when it is read; nothing about that is stored here.
CREATE TABLE upgrade_runs (
  run_id uuid PRIMARY KEY REFERENCES runs(id) ON DELETE CASCADE,
  upgrade_id uuid NOT NULL REFERENCES upgrades(id) ON DELETE CASCADE,
  step text NOT NULL
);
CREATE INDEX upgrade_runs_step ON upgrade_runs(upgrade_id, step);
