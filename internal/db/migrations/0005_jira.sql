-- Jira: who has seen which issue with their own token, and the work queues of the sync jobs.
-- viewer is a user id, or 'service' for the service token. A cached issue is shown only to a viewer listed here.
CREATE TABLE jira_access ( viewer text NOT NULL, issue_key text NOT NULL, checked_at timestamptz NOT NULL DEFAULT now(), PRIMARY KEY (viewer, issue_key) );
CREATE TABLE jira_comment_sync ( issue_key text NOT NULL, message_id uuid NOT NULL REFERENCES messages(id) ON DELETE CASCADE, attempts int NOT NULL DEFAULT 0,
  next_at timestamptz NOT NULL DEFAULT now(), done_at timestamptz, error text NOT NULL DEFAULT '', PRIMARY KEY (issue_key, message_id) );
CREATE INDEX jira_comment_sync_due ON jira_comment_sync(next_at) WHERE done_at IS NULL;
CREATE TABLE jira_seen ( id text PRIMARY KEY, at timestamptz NOT NULL DEFAULT now() );
CREATE TABLE jira_sub_posts ( subscription_id uuid NOT NULL REFERENCES jira_subscriptions(id) ON DELETE CASCADE, issue_key text NOT NULL, message_id uuid,
  lines text[] NOT NULL DEFAULT '{}', posted_at timestamptz NOT NULL DEFAULT 'epoch', PRIMARY KEY (subscription_id, issue_key) );
CREATE TABLE jira_board_cache ( board_id uuid NOT NULL REFERENCES boards(id) ON DELETE CASCADE, viewer text NOT NULL, keys text[] NOT NULL, fetched_at timestamptz NOT NULL DEFAULT now(), PRIMARY KEY (board_id, viewer) );
CREATE TABLE jira_state ( name text PRIMARY KEY, at timestamptz NOT NULL DEFAULT now() );
CREATE INDEX jira_links_message ON jira_links(message_id);
