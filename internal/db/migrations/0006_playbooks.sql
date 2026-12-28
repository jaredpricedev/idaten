-- Playbook runs keep a copy of the settings they started with, so editing a playbook never changes a run in flight.
ALTER TABLE runs
  ADD COLUMN severities text[] NOT NULL DEFAULT '{}',
  ADD COLUMN broadcast_channel_ids uuid[] NOT NULL DEFAULT '{}',
  ADD COLUMN retrospective_template text NOT NULL DEFAULT '',
  ADD COLUMN update_reminded_at timestamptz,
  ADD COLUMN status_message_id uuid,
  ADD COLUMN creator_id uuid;
CREATE INDEX runs_channel ON runs(channel_id);
CREATE INDEX runs_update_due ON runs(next_update_at) WHERE status = 'active' AND next_update_at IS NOT NULL;
ALTER TABLE run_tasks ADD COLUMN reminded_at timestamptz;
CREATE INDEX run_tasks_due ON run_tasks(due_at) WHERE state IN ('open','in_progress') AND reminded_at IS NULL;
CREATE INDEX run_tasks_assignee ON run_tasks(assignee_id) WHERE state IN ('open','in_progress');
CREATE UNIQUE INDEX run_events_pinned ON run_events(run_id, message_id) WHERE kind = 'pinned';
-- How far the trigger-phrase job has read the message log.
CREATE TABLE playbook_cursor ( id int PRIMARY KEY CHECK (id = 1), seq bigint NOT NULL );
