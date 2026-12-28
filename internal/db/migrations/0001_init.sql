-- Muster schema. Migrations are forward-only, additive, and safe to run while the previous version serves traffic.
CREATE EXTENSION IF NOT EXISTS pg_trgm;

-- ───────────── identity
CREATE TABLE users (
  id            uuid PRIMARY KEY,
  username      text NOT NULL UNIQUE CHECK (username ~ '^[a-z0-9][a-z0-9._-]{0,63}$'),
  email         text NOT NULL UNIQUE,
  display_name  text NOT NULL DEFAULT '',
  title         text NOT NULL DEFAULT '',
  avatar_file   uuid,
  kind          text NOT NULL DEFAULT 'person' CHECK (kind IN ('person','bot')),
  owner_id      uuid REFERENCES users(id),             -- bots: the owner
  is_guest      boolean NOT NULL DEFAULT false,
  roles         text[] NOT NULL DEFAULT '{}',          -- names in roles table
  auth_source   text NOT NULL DEFAULT 'oidc' CHECK (auth_source IN ('oidc','local','bot','import')),
  oidc_issuer   text,
  oidc_subject  text,
  password_hash text,                                   -- local break-glass accounts only, PBKDF2-SHA256
  attributes    jsonb NOT NULL DEFAULT '{}',            -- from OIDC claims; used by channel access rules. {"clearance":["secret"]}
  prefs         jsonb NOT NULL DEFAULT '{}',
  timezone      text NOT NULL DEFAULT 'UTC',
  manual_status text NOT NULL DEFAULT '' CHECK (manual_status IN ('','away','dnd','offline')),
  status_until  timestamptz,
  status_emoji  text NOT NULL DEFAULT '',
  status_text   text NOT NULL DEFAULT '',
  last_active_at timestamptz,
  terms_accepted_id uuid,
  terms_accepted_at timestamptz,
  deactivated_at timestamptz,
  created_at    timestamptz NOT NULL DEFAULT now(),
  updated_at    timestamptz NOT NULL DEFAULT now(),
  UNIQUE (oidc_issuer, oidc_subject)
);
CREATE INDEX users_trgm ON users USING gin ((username || ' ' || display_name || ' ' || email) gin_trgm_ops);

CREATE TABLE sessions (
  id          uuid PRIMARY KEY,
  token_hash  bytea NOT NULL UNIQUE,                    -- sha256 of the cookie value
  user_id     uuid NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  oidc_sid    text,                                      -- Keycloak session id, for back-channel logout
  id_token    text,                                      -- id_token_hint for RP-initiated logout
  refresh_enc bytea,                                     -- AES-GCM sealed refresh token
  user_agent  text NOT NULL DEFAULT '',
  ip          text NOT NULL DEFAULT '',
  created_at  timestamptz NOT NULL DEFAULT now(),
  last_seen_at timestamptz NOT NULL DEFAULT now(),
  checked_at  timestamptz NOT NULL DEFAULT now(),       -- last time the refresh token was revalidated with the IdP
  expires_at  timestamptz NOT NULL
);
CREATE INDEX sessions_user ON sessions(user_id);
CREATE INDEX sessions_sid ON sessions(oidc_sid);

CREATE TABLE oidc_flows (                                -- login state shared by every pod
  state       text PRIMARY KEY,
  nonce       text NOT NULL,
  verifier    text NOT NULL,
  redirect_to text NOT NULL DEFAULT '/',
  binding_hash bytea NOT NULL,                           -- sha256 of the browser-binding cookie
  created_at  timestamptz NOT NULL DEFAULT now()
);

CREATE TABLE access_tokens (                             -- personal and bot tokens
  id          uuid PRIMARY KEY,
  user_id     uuid NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  token_hash  bytea NOT NULL UNIQUE,
  name        text NOT NULL,
  last_used_at timestamptz,
  expires_at  timestamptz,
  created_at  timestamptz NOT NULL DEFAULT now()
);

CREATE TABLE roles (
  name        text PRIMARY KEY,
  display_name text NOT NULL,
  permissions text[] NOT NULL DEFAULT '{}',
  built_in    boolean NOT NULL DEFAULT false
);
INSERT INTO roles(name,display_name,permissions,built_in) VALUES
 ('system_admin','System admin','{*}',true),
 ('user_manager','User manager','{users.read,users.manage,groups.manage,teams.manage}',true),
 ('compliance_officer','Compliance officer','{audit.read,compliance.manage,messages.read_any}',true),
 ('integration_manager','Integration manager','{integrations.manage,jira.manage}',true),
 ('viewer','Read-only admin','{users.read,audit.read,settings.read}',true);

CREATE TABLE groups (
  id           uuid PRIMARY KEY,
  name         text NOT NULL UNIQUE,                     -- @mention handle
  display_name text NOT NULL,
  source       text NOT NULL DEFAULT 'custom' CHECK (source IN ('custom','oidc')),
  external_id  text UNIQUE,                              -- Keycloak group path, e.g. /platform/sre
  mentionable  boolean NOT NULL DEFAULT true,
  created_at   timestamptz NOT NULL DEFAULT now()
);
CREATE TABLE group_members (
  group_id uuid NOT NULL REFERENCES groups(id) ON DELETE CASCADE,
  user_id  uuid NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  PRIMARY KEY (group_id, user_id)
);
CREATE INDEX group_members_user ON group_members(user_id);
CREATE TABLE group_links (                               -- group membership drives team, channel or role membership
  id        uuid PRIMARY KEY,
  group_id  uuid NOT NULL REFERENCES groups(id) ON DELETE CASCADE,
  kind      text NOT NULL CHECK (kind IN ('team','channel','role')),
  target    text NOT NULL,                               -- team id, channel id or role name
  as_admin  boolean NOT NULL DEFAULT false,
  UNIQUE (group_id, kind, target)
);

-- ───────────── teams and channels
CREATE TABLE teams (
  id           uuid PRIMARY KEY,
  slug         text NOT NULL UNIQUE CHECK (slug ~ '^[a-z0-9][a-z0-9-]{0,62}$'),
  name         text NOT NULL,
  description  text NOT NULL DEFAULT '',
  open         boolean NOT NULL DEFAULT false,           -- anyone signed in may join
  retention_days int,                                    -- null = inherit
  archived_at  timestamptz,
  created_at   timestamptz NOT NULL DEFAULT now()
);
CREATE TABLE team_members (
  team_id uuid NOT NULL REFERENCES teams(id) ON DELETE CASCADE,
  user_id uuid NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  role    text NOT NULL DEFAULT 'member' CHECK (role IN ('member','admin')),
  source  text NOT NULL DEFAULT 'manual' CHECK (source IN ('manual','group')),
  joined_at timestamptz NOT NULL DEFAULT now(),
  PRIMARY KEY (team_id, user_id)
);
CREATE INDEX team_members_user ON team_members(user_id);

CREATE TABLE channels (
  id           uuid PRIMARY KEY,
  team_id      uuid REFERENCES teams(id),                -- null for direct and group messages
  kind         text NOT NULL CHECK (kind IN ('public','private','dm','group')),
  slug         text NOT NULL,                            -- dm/group: sorted member ids hash
  name         text NOT NULL DEFAULT '',
  purpose      text NOT NULL DEFAULT '',
  header       text NOT NULL DEFAULT '',
  posting      text NOT NULL DEFAULT 'everyone' CHECK (posting IN ('everyone','admins')), -- 'admins' = announcement channel
  classification text NOT NULL DEFAULT '',               -- key of a marking in settings.classification
  access_policy jsonb,                                   -- {"all":[{"attr":"clearance","op":"in","values":["secret"]}]}
  retention_days int,
  creator_id   uuid REFERENCES users(id),
  archived_at  timestamptz,
  created_at   timestamptz NOT NULL DEFAULT now(),
  updated_at   timestamptz NOT NULL DEFAULT now(),
  last_seq     bigint NOT NULL DEFAULT 0,
  last_message_at timestamptz,
  CHECK ((kind IN ('dm','group')) = (team_id IS NULL))
);
CREATE UNIQUE INDEX channels_team_slug ON channels(team_id, slug) WHERE team_id IS NOT NULL;
CREATE UNIQUE INDEX channels_direct_slug ON channels(slug) WHERE team_id IS NULL;
CREATE INDEX channels_name_trgm ON channels USING gin ((name || ' ' || slug || ' ' || purpose) gin_trgm_ops);

CREATE TABLE channel_members (
  channel_id uuid NOT NULL REFERENCES channels(id) ON DELETE CASCADE,
  user_id    uuid NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  role       text NOT NULL DEFAULT 'member' CHECK (role IN ('member','admin')),
  source     text NOT NULL DEFAULT 'manual' CHECK (source IN ('manual','group')),
  last_read_seq bigint NOT NULL DEFAULT 0,
  mention_count int NOT NULL DEFAULT 0,                  -- reset on read; excludes thread replies
  notify     text NOT NULL DEFAULT 'default' CHECK (notify IN ('default','all','mentions','none')),
  muted      boolean NOT NULL DEFAULT false,
  hidden     boolean NOT NULL DEFAULT false,             -- closed dm
  joined_at  timestamptz NOT NULL DEFAULT now(),
  PRIMARY KEY (channel_id, user_id)
);
CREATE INDEX channel_members_user ON channel_members(user_id);

CREATE TABLE sidebar_sections (
  id       uuid PRIMARY KEY,
  user_id  uuid NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  team_id  uuid NOT NULL REFERENCES teams(id) ON DELETE CASCADE,
  name     text NOT NULL,
  position int NOT NULL DEFAULT 0,
  collapsed boolean NOT NULL DEFAULT false,
  sort     text NOT NULL DEFAULT 'manual' CHECK (sort IN ('manual','alpha','recent')),
  channel_ids uuid[] NOT NULL DEFAULT '{}'
);
CREATE INDEX sidebar_sections_user ON sidebar_sections(user_id, team_id);

CREATE TABLE channel_bookmarks (
  id uuid PRIMARY KEY, channel_id uuid NOT NULL REFERENCES channels(id) ON DELETE CASCADE,
  title text NOT NULL, url text NOT NULL DEFAULT '', file_id uuid, emoji text NOT NULL DEFAULT '',
  position int NOT NULL DEFAULT 0, creator_id uuid REFERENCES users(id), created_at timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX channel_bookmarks_ch ON channel_bookmarks(channel_id);

-- ───────────── messages
CREATE SEQUENCE message_seq;
CREATE TABLE messages (
  id          uuid PRIMARY KEY,
  seq         bigint NOT NULL UNIQUE,                    -- total order; assigned under the event lock
  channel_id  uuid NOT NULL REFERENCES channels(id),
  user_id     uuid NOT NULL REFERENCES users(id),
  root_id     uuid REFERENCES messages(id),              -- null = top level
  kind        text NOT NULL DEFAULT 'user' CHECK (kind IN ('user','system','bot','run','jira','call','page')),
  body        text NOT NULL DEFAULT '',
  props       jsonb NOT NULL DEFAULT '{}',               -- attachments, webhook overrides, card references, system message data
  priority    text NOT NULL DEFAULT '' CHECK (priority IN ('','important','urgent')),
  ack_requested boolean NOT NULL DEFAULT false,
  persistent  boolean NOT NULL DEFAULT false,            -- re-notify mentioned people until they acknowledge
  burn_seconds int,                                      -- burn-on-read timer; body is withheld until revealed
  expires_at  timestamptz,
  client_id   text,                                      -- idempotency key from the sender
  pinned_at   timestamptz,
  pinned_by   uuid,
  reply_count int NOT NULL DEFAULT 0,
  last_reply_at timestamptz,
  last_reply_seq bigint,
  edited_at   timestamptz,
  deleted_at  timestamptz,
  deleted_by  uuid,
  created_at  timestamptz NOT NULL DEFAULT now(),
  search      tsvector GENERATED ALWAYS AS (to_tsvector('simple', left(body, 200000)) || to_tsvector('english', left(body, 200000))) STORED
);
CREATE INDEX messages_channel ON messages(channel_id, seq DESC) WHERE root_id IS NULL AND deleted_at IS NULL;
CREATE INDEX messages_channel_all ON messages(channel_id, seq);
CREATE INDEX messages_thread ON messages(root_id, seq) WHERE root_id IS NOT NULL;
CREATE INDEX messages_search ON messages USING gin (search) WHERE deleted_at IS NULL;
CREATE INDEX messages_body_trgm ON messages USING gin (body gin_trgm_ops) WHERE deleted_at IS NULL;
CREATE INDEX messages_user ON messages(user_id, seq DESC);
CREATE INDEX messages_pinned ON messages(channel_id) WHERE pinned_at IS NOT NULL;
CREATE INDEX messages_created ON messages(created_at);
CREATE INDEX messages_expires ON messages(expires_at) WHERE expires_at IS NOT NULL;
CREATE UNIQUE INDEX messages_client ON messages(user_id, client_id) WHERE client_id IS NOT NULL;

CREATE TABLE message_revisions (                          -- every edit and delete, kept for compliance
  id uuid PRIMARY KEY, message_id uuid NOT NULL REFERENCES messages(id) ON DELETE CASCADE,
  body text NOT NULL, props jsonb NOT NULL DEFAULT '{}', action text NOT NULL CHECK (action IN ('edit','delete')),
  actor_id uuid, created_at timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX message_revisions_msg ON message_revisions(message_id);

CREATE TABLE mentions (                                   -- who a message is for; drives catch-up and notifications
  message_id uuid NOT NULL REFERENCES messages(id) ON DELETE CASCADE,
  user_id    uuid NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  reason     text NOT NULL CHECK (reason IN ('direct','channel','here','group','thread','dm','keyword')),
  seq        bigint NOT NULL,
  done_at    timestamptz,                                 -- cleared from catch-up
  PRIMARY KEY (message_id, user_id)
);
CREATE INDEX mentions_user ON mentions(user_id, seq DESC);
CREATE INDEX mentions_open ON mentions(user_id, seq DESC) WHERE done_at IS NULL;

CREATE TABLE threads_followed (
  root_id  uuid NOT NULL REFERENCES messages(id) ON DELETE CASCADE,
  user_id  uuid NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  following boolean NOT NULL DEFAULT true,
  last_read_seq bigint NOT NULL DEFAULT 0,
  mention_count int NOT NULL DEFAULT 0,
  PRIMARY KEY (root_id, user_id)
);
CREATE INDEX threads_followed_user ON threads_followed(user_id) WHERE following;

CREATE TABLE reactions (
  message_id uuid NOT NULL REFERENCES messages(id) ON DELETE CASCADE,
  user_id uuid NOT NULL REFERENCES users(id), emoji text NOT NULL,
  created_at timestamptz NOT NULL DEFAULT now(), PRIMARY KEY (message_id, user_id, emoji)
);
CREATE TABLE acknowledgements (
  message_id uuid NOT NULL REFERENCES messages(id) ON DELETE CASCADE,
  user_id uuid NOT NULL REFERENCES users(id), created_at timestamptz NOT NULL DEFAULT now(), PRIMARY KEY (message_id, user_id)
);
CREATE TABLE burn_reveals (
  message_id uuid NOT NULL REFERENCES messages(id) ON DELETE CASCADE,
  user_id uuid NOT NULL REFERENCES users(id), revealed_at timestamptz NOT NULL DEFAULT now(), PRIMARY KEY (message_id, user_id)
);
CREATE TABLE saved_messages (
  user_id uuid NOT NULL REFERENCES users(id) ON DELETE CASCADE, message_id uuid NOT NULL REFERENCES messages(id) ON DELETE CASCADE,
  remind_at timestamptz, reminded_at timestamptz, created_at timestamptz NOT NULL DEFAULT now(), PRIMARY KEY (user_id, message_id)
);
CREATE INDEX saved_remind ON saved_messages(remind_at) WHERE remind_at IS NOT NULL AND reminded_at IS NULL;
CREATE TABLE drafts (
  user_id uuid NOT NULL REFERENCES users(id) ON DELETE CASCADE, channel_id uuid NOT NULL REFERENCES channels(id) ON DELETE CASCADE,
  root_id uuid NOT NULL DEFAULT '00000000-0000-0000-0000-000000000000', body text NOT NULL, props jsonb NOT NULL DEFAULT '{}',
  updated_at timestamptz NOT NULL DEFAULT now(), PRIMARY KEY (user_id, channel_id, root_id)
);
CREATE TABLE scheduled_messages (
  id uuid PRIMARY KEY, user_id uuid NOT NULL REFERENCES users(id) ON DELETE CASCADE, channel_id uuid NOT NULL REFERENCES channels(id) ON DELETE CASCADE,
  root_id uuid, body text NOT NULL, props jsonb NOT NULL DEFAULT '{}', file_ids uuid[] NOT NULL DEFAULT '{}', priority text NOT NULL DEFAULT '',
  send_at timestamptz NOT NULL, sent_at timestamptz, error text NOT NULL DEFAULT '', created_at timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX scheduled_due ON scheduled_messages(send_at) WHERE sent_at IS NULL AND error = '';

CREATE TABLE files (
  id uuid PRIMARY KEY, user_id uuid REFERENCES users(id), channel_id uuid REFERENCES channels(id), message_id uuid REFERENCES messages(id) ON DELETE SET NULL,
  purpose text NOT NULL DEFAULT 'message' CHECK (purpose IN ('message','avatar','emoji','export','page','brand')),
  name text NOT NULL, mime text NOT NULL, size bigint NOT NULL, sha256 text NOT NULL, width int, height int, has_thumb boolean NOT NULL DEFAULT false,
  storage_key text NOT NULL, deleted_at timestamptz, created_at timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX files_message ON files(message_id);
CREATE INDEX files_channel ON files(channel_id, created_at DESC);
CREATE INDEX files_name_trgm ON files USING gin (name gin_trgm_ops);
CREATE TABLE custom_emoji ( name text PRIMARY KEY CHECK (name ~ '^[a-z0-9_+-]{1,64}$'), file_id uuid NOT NULL REFERENCES files(id), creator_id uuid REFERENCES users(id), created_at timestamptz NOT NULL DEFAULT now() );

-- ───────────── events: a short durable log. Clients resume from their last id, so a dropped socket never loses a message.
CREATE TABLE events (
  id bigserial PRIMARY KEY, type text NOT NULL,
  audience text NOT NULL CHECK (audience IN ('user','channel','team','all')), target uuid,
  except_user uuid, data jsonb NOT NULL, created_at timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX events_created ON events(created_at);
CREATE INDEX events_target ON events(target, id);
CREATE TABLE connections ( pod text NOT NULL, user_id uuid NOT NULL REFERENCES users(id) ON DELETE CASCADE, count int NOT NULL, active boolean NOT NULL DEFAULT true, updated_at timestamptz NOT NULL DEFAULT now(), PRIMARY KEY (pod, user_id) );
CREATE INDEX connections_user ON connections(user_id);

-- ───────────── notifications
CREATE TABLE push_subscriptions ( id uuid PRIMARY KEY, user_id uuid NOT NULL REFERENCES users(id) ON DELETE CASCADE, endpoint text NOT NULL UNIQUE, p256dh text NOT NULL, auth text NOT NULL, user_agent text NOT NULL DEFAULT '', created_at timestamptz NOT NULL DEFAULT now(), last_ok_at timestamptz, failures int NOT NULL DEFAULT 0 );
CREATE TABLE notification_queue (                         -- delivery is a queue with retries, so a pod restart cannot drop one
  id bigserial PRIMARY KEY, user_id uuid NOT NULL REFERENCES users(id) ON DELETE CASCADE, message_id uuid REFERENCES messages(id) ON DELETE CASCADE,
  kind text NOT NULL, payload jsonb NOT NULL DEFAULT '{}', run_at timestamptz NOT NULL DEFAULT now(), attempts int NOT NULL DEFAULT 0, done_at timestamptz, outcome text NOT NULL DEFAULT '', created_at timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX notification_due ON notification_queue(run_at) WHERE done_at IS NULL;
CREATE INDEX notification_user ON notification_queue(user_id, id DESC);

-- ───────────── work: Jira
CREATE TABLE jira_accounts ( user_id uuid PRIMARY KEY REFERENCES users(id) ON DELETE CASCADE, token_enc bytea NOT NULL, jira_username text NOT NULL, jira_display text NOT NULL DEFAULT '', verified_at timestamptz NOT NULL DEFAULT now() );
CREATE TABLE jira_issues ( key text PRIMARY KEY, project text NOT NULL, summary text NOT NULL, status text NOT NULL, status_category text NOT NULL, issue_type text NOT NULL DEFAULT '', priority text NOT NULL DEFAULT '', assignee text NOT NULL DEFAULT '', assignee_display text NOT NULL DEFAULT '', data jsonb NOT NULL DEFAULT '{}', jira_updated timestamptz, fetched_at timestamptz NOT NULL DEFAULT now() );
CREATE TABLE jira_links ( issue_key text NOT NULL, message_id uuid NOT NULL REFERENCES messages(id) ON DELETE CASCADE, channel_id uuid NOT NULL REFERENCES channels(id) ON DELETE CASCADE, relation text NOT NULL DEFAULT 'mention' CHECK (relation IN ('mention','created')), sync_comments boolean NOT NULL DEFAULT false, created_at timestamptz NOT NULL DEFAULT now(), PRIMARY KEY (issue_key, message_id) );
CREATE TABLE jira_subscriptions ( id uuid PRIMARY KEY, channel_id uuid NOT NULL REFERENCES channels(id) ON DELETE CASCADE, name text NOT NULL, project text NOT NULL, filter jsonb NOT NULL DEFAULT '{}', events text[] NOT NULL DEFAULT '{created,transitioned,commented,assigned}', creator_id uuid REFERENCES users(id), created_at timestamptz NOT NULL DEFAULT now() );

-- ───────────── work: boards
CREATE TABLE boards ( id uuid PRIMARY KEY, team_id uuid NOT NULL REFERENCES teams(id), channel_id uuid REFERENCES channels(id), name text NOT NULL, description text NOT NULL DEFAULT '', kind text NOT NULL DEFAULT 'local' CHECK (kind IN ('local','jira')), jql text NOT NULL DEFAULT '', columns jsonb NOT NULL DEFAULT '[]', creator_id uuid REFERENCES users(id), archived_at timestamptz, created_at timestamptz NOT NULL DEFAULT now() );
CREATE TABLE cards ( id uuid PRIMARY KEY, board_id uuid NOT NULL REFERENCES boards(id) ON DELETE CASCADE, column_id text NOT NULL, position double precision NOT NULL, title text NOT NULL, body text NOT NULL DEFAULT '', assignee_id uuid REFERENCES users(id), due_on date, labels text[] NOT NULL DEFAULT '{}', jira_key text, message_id uuid REFERENCES messages(id) ON DELETE SET NULL, creator_id uuid REFERENCES users(id), done_at timestamptz, version int NOT NULL DEFAULT 1, created_at timestamptz NOT NULL DEFAULT now(), updated_at timestamptz NOT NULL DEFAULT now() );
CREATE INDEX cards_board ON cards(board_id, column_id, position);

-- ───────────── work: playbooks
CREATE TABLE playbooks ( id uuid PRIMARY KEY, team_id uuid NOT NULL REFERENCES teams(id), name text NOT NULL, description text NOT NULL DEFAULT '', definition jsonb NOT NULL, creator_id uuid REFERENCES users(id), archived_at timestamptz, created_at timestamptz NOT NULL DEFAULT now(), updated_at timestamptz NOT NULL DEFAULT now() );
CREATE TABLE runs ( id uuid PRIMARY KEY, playbook_id uuid REFERENCES playbooks(id), team_id uuid NOT NULL REFERENCES teams(id), channel_id uuid REFERENCES channels(id), name text NOT NULL, summary text NOT NULL DEFAULT '', owner_id uuid REFERENCES users(id), status text NOT NULL DEFAULT 'active' CHECK (status IN ('active','finished')), severity text NOT NULL DEFAULT '', update_every_minutes int, next_update_at timestamptz, retrospective text NOT NULL DEFAULT '', retrospective_done_at timestamptz, jira_key text, started_at timestamptz NOT NULL DEFAULT now(), finished_at timestamptz );
CREATE INDEX runs_team ON runs(team_id, status);
CREATE TABLE run_tasks ( id uuid PRIMARY KEY, run_id uuid NOT NULL REFERENCES runs(id) ON DELETE CASCADE, checklist text NOT NULL, position int NOT NULL, title text NOT NULL, description text NOT NULL DEFAULT '', command text NOT NULL DEFAULT '', assignee_id uuid REFERENCES users(id), due_at timestamptz, state text NOT NULL DEFAULT 'open' CHECK (state IN ('open','in_progress','done','skipped')), changed_by uuid, changed_at timestamptz );
CREATE INDEX run_tasks_run ON run_tasks(run_id, position);
CREATE TABLE run_events ( id bigserial PRIMARY KEY, run_id uuid NOT NULL REFERENCES runs(id) ON DELETE CASCADE, kind text NOT NULL, actor_id uuid, message_id uuid, text text NOT NULL DEFAULT '', at timestamptz NOT NULL DEFAULT now() );
CREATE INDEX run_events_run ON run_events(run_id, at);

-- ───────────── collaborate: pages and calls
CREATE TABLE pages ( id uuid PRIMARY KEY, channel_id uuid NOT NULL REFERENCES channels(id), parent_id uuid REFERENCES pages(id), title text NOT NULL DEFAULT 'Untitled', emoji text NOT NULL DEFAULT '', body_text text NOT NULL DEFAULT '', creator_id uuid REFERENCES users(id), updated_by uuid, position double precision NOT NULL DEFAULT 0, archived_at timestamptz, created_at timestamptz NOT NULL DEFAULT now(), updated_at timestamptz NOT NULL DEFAULT now(), search tsvector GENERATED ALWAYS AS (to_tsvector('english', title || ' ' || left(body_text, 200000))) STORED );
CREATE INDEX pages_channel ON pages(channel_id) WHERE archived_at IS NULL;
CREATE INDEX pages_search ON pages USING gin(search);
CREATE TABLE page_updates ( id bigserial PRIMARY KEY, page_id uuid NOT NULL REFERENCES pages(id) ON DELETE CASCADE, user_id uuid, data bytea NOT NULL, snapshot boolean NOT NULL DEFAULT false, created_at timestamptz NOT NULL DEFAULT now() );
CREATE INDEX page_updates_page ON page_updates(page_id, id);
CREATE TABLE page_versions ( id uuid PRIMARY KEY, page_id uuid NOT NULL REFERENCES pages(id) ON DELETE CASCADE, user_id uuid, title text NOT NULL, body_text text NOT NULL, state bytea NOT NULL, created_at timestamptz NOT NULL DEFAULT now() );
CREATE TABLE calls ( id uuid PRIMARY KEY, channel_id uuid NOT NULL REFERENCES channels(id), started_by uuid REFERENCES users(id), message_id uuid, started_at timestamptz NOT NULL DEFAULT now(), ended_at timestamptz );
CREATE UNIQUE INDEX calls_live ON calls(channel_id) WHERE ended_at IS NULL;
CREATE TABLE call_participants ( call_id uuid NOT NULL REFERENCES calls(id) ON DELETE CASCADE, user_id uuid NOT NULL REFERENCES users(id), joined_at timestamptz NOT NULL DEFAULT now(), last_seen_at timestamptz NOT NULL DEFAULT now(), left_at timestamptz, muted boolean NOT NULL DEFAULT true, sharing boolean NOT NULL DEFAULT false, hand_raised boolean NOT NULL DEFAULT false, PRIMARY KEY (call_id, user_id) );

-- ───────────── integrations
CREATE TABLE incoming_webhooks ( id text PRIMARY KEY, team_id uuid NOT NULL REFERENCES teams(id), channel_id uuid NOT NULL REFERENCES channels(id), name text NOT NULL, icon_url text NOT NULL DEFAULT '', locked_channel boolean NOT NULL DEFAULT true, creator_id uuid NOT NULL REFERENCES users(id), bot_id uuid NOT NULL REFERENCES users(id), last_used_at timestamptz, created_at timestamptz NOT NULL DEFAULT now() );
CREATE TABLE outgoing_webhooks ( id uuid PRIMARY KEY, team_id uuid NOT NULL REFERENCES teams(id), channel_id uuid REFERENCES channels(id), name text NOT NULL, trigger_words text[] NOT NULL DEFAULT '{}', url text NOT NULL, secret_enc bytea NOT NULL, creator_id uuid NOT NULL REFERENCES users(id), enabled boolean NOT NULL DEFAULT true, created_at timestamptz NOT NULL DEFAULT now() );
CREATE TABLE slash_commands ( id uuid PRIMARY KEY, team_id uuid NOT NULL REFERENCES teams(id), trigger text NOT NULL, url text NOT NULL, description text NOT NULL DEFAULT '', hint text NOT NULL DEFAULT '', secret_enc bytea NOT NULL, creator_id uuid NOT NULL REFERENCES users(id), created_at timestamptz NOT NULL DEFAULT now(), UNIQUE(team_id, trigger) );
CREATE TABLE webhook_deliveries ( id bigserial PRIMARY KEY, webhook_id uuid NOT NULL, payload jsonb NOT NULL, run_at timestamptz NOT NULL DEFAULT now(), attempts int NOT NULL DEFAULT 0, done_at timestamptz, status int, error text NOT NULL DEFAULT '', created_at timestamptz NOT NULL DEFAULT now() );
CREATE INDEX webhook_due ON webhook_deliveries(run_at) WHERE done_at IS NULL;

-- ───────────── administration and compliance
CREATE TABLE settings ( key text PRIMARY KEY, value jsonb NOT NULL, updated_by uuid, updated_at timestamptz NOT NULL DEFAULT now() );
CREATE TABLE audit_log ( id bigserial PRIMARY KEY, at timestamptz NOT NULL DEFAULT now(), actor_id uuid, actor_name text NOT NULL DEFAULT '', action text NOT NULL, target_type text NOT NULL DEFAULT '', target_id text NOT NULL DEFAULT '', outcome text NOT NULL DEFAULT 'success', ip text NOT NULL DEFAULT '', session_id uuid, detail jsonb NOT NULL DEFAULT '{}' );
CREATE INDEX audit_at ON audit_log(at DESC);
CREATE INDEX audit_actor ON audit_log(actor_id, at DESC);
CREATE INDEX audit_action ON audit_log(action, at DESC);
CREATE RULE audit_no_update AS ON UPDATE TO audit_log DO INSTEAD NOTHING;
CREATE TABLE legal_holds ( id uuid PRIMARY KEY, name text NOT NULL, reason text NOT NULL DEFAULT '', user_ids uuid[] NOT NULL DEFAULT '{}', channel_ids uuid[] NOT NULL DEFAULT '{}', starts_at timestamptz, ends_at timestamptz, creator_id uuid REFERENCES users(id), released_at timestamptz, created_at timestamptz NOT NULL DEFAULT now() );
CREATE TABLE compliance_exports ( id uuid PRIMARY KEY, name text NOT NULL, params jsonb NOT NULL, status text NOT NULL DEFAULT 'queued' CHECK (status IN ('queued','running','done','failed')), file_id uuid REFERENCES files(id), messages bigint NOT NULL DEFAULT 0, error text NOT NULL DEFAULT '', creator_id uuid REFERENCES users(id), locked_until timestamptz, created_at timestamptz NOT NULL DEFAULT now(), finished_at timestamptz );
CREATE TABLE terms_of_service ( id uuid PRIMARY KEY, body text NOT NULL, creator_id uuid REFERENCES users(id), created_at timestamptz NOT NULL DEFAULT now() );
CREATE TABLE import_map ( source text NOT NULL, kind text NOT NULL, external_key text NOT NULL, id uuid NOT NULL, PRIMARY KEY (source, kind, external_key) );
CREATE TABLE job_state ( name text PRIMARY KEY, last_run_at timestamptz, last_error text NOT NULL DEFAULT '', data jsonb NOT NULL DEFAULT '{}' );
CREATE TABLE ai_usage ( id bigserial PRIMARY KEY, user_id uuid REFERENCES users(id), feature text NOT NULL, model text NOT NULL, prompt_tokens int NOT NULL DEFAULT 0, completion_tokens int NOT NULL DEFAULT 0, at timestamptz NOT NULL DEFAULT now() );
