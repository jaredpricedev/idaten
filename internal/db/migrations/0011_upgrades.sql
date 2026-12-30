-- Upgrade paths: where each approved version is on its way through the environments, and whose turn it is.
CREATE TABLE upgrade_flows (                              -- one per team: the stages, and who does what
  team_id uuid PRIMARY KEY REFERENCES teams(id) ON DELETE CASCADE,
  definition jsonb NOT NULL, version int NOT NULL DEFAULT 1,
  updated_by uuid REFERENCES users(id), updated_at timestamptz NOT NULL DEFAULT now()
);
CREATE TABLE upgrades (
  id uuid PRIMARY KEY, team_id uuid NOT NULL REFERENCES teams(id) ON DELETE CASCADE,
  app text NOT NULL, from_version text NOT NULL DEFAULT '',
  -- what the ticket said when it was last read; the marks themselves are in upgrade_events
  ticket text NOT NULL DEFAULT '', ticket_by uuid REFERENCES users(id), ticket_title text NOT NULL DEFAULT '', ticket_status text NOT NULL DEFAULT '', ticket_category text NOT NULL DEFAULT '', ticket_updated timestamptz,
  message_id uuid REFERENCES messages(id) ON DELETE SET NULL,
  creator_id uuid REFERENCES users(id), ended_at timestamptz, created_at timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX upgrades_team ON upgrades(team_id) WHERE ended_at IS NULL;
CREATE INDEX upgrades_ended ON upgrades(team_id, ended_at DESC) WHERE ended_at IS NOT NULL;
CREATE INDEX upgrades_ticket ON upgrades(ticket) WHERE ended_at IS NULL AND ticket <> '';
CREATE TABLE upgrade_events (                             -- one row per action, never edited: the state is worked out from these
  id bigserial PRIMARY KEY, upgrade_id uuid NOT NULL REFERENCES upgrades(id) ON DELETE CASCADE,
  action text NOT NULL, step text NOT NULL DEFAULT '', text text NOT NULL DEFAULT '', data jsonb NOT NULL DEFAULT '{}',
  actor_id uuid REFERENCES users(id),                     -- null: Muster read it from Jira or a version report
  at timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX upgrade_events_upgrade ON upgrade_events(upgrade_id, id);
CREATE TABLE upgrade_turns (                              -- who the next step waits for; drives Catch up
  upgrade_id uuid NOT NULL REFERENCES upgrades(id) ON DELETE CASCADE, user_id uuid NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  step text NOT NULL, label text NOT NULL, since timestamptz NOT NULL, starts_at timestamptz NOT NULL DEFAULT now(), told_at timestamptz,
  PRIMARY KEY (upgrade_id, user_id)
);
CREATE INDEX upgrade_turns_user ON upgrade_turns(user_id);
CREATE INDEX upgrade_turns_untold ON upgrade_turns(starts_at) WHERE told_at IS NULL;
CREATE TABLE pauses (                                     -- a pause that belongs to no upgrade, such as a demo
  id uuid PRIMARY KEY, team_id uuid NOT NULL REFERENCES teams(id) ON DELETE CASCADE, stage_id text NOT NULL, text text NOT NULL,
  from_at timestamptz NOT NULL, to_at timestamptz, creator_id uuid REFERENCES users(id), lifted_at timestamptz, lifted_by uuid REFERENCES users(id), created_at timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX pauses_team ON pauses(team_id, from_at);
CREATE TABLE running_versions (                           -- what each environment reports it runs
  team_id uuid NOT NULL REFERENCES teams(id) ON DELETE CASCADE, environment text NOT NULL, app text NOT NULL, versions text[] NOT NULL,
  reporter_id uuid REFERENCES users(id), reported_at timestamptz NOT NULL DEFAULT now(), PRIMARY KEY (team_id, environment, app)
);
