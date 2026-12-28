-- Which message an alert group or Flux object last posted, so a later state change edits it instead of posting again.
CREATE TABLE webhook_alerts (
  webhook_id text NOT NULL,
  channel_id uuid NOT NULL REFERENCES channels(id) ON DELETE CASCADE,
  key        text NOT NULL,
  message_id uuid NOT NULL REFERENCES messages(id) ON DELETE CASCADE,
  count      int NOT NULL DEFAULT 1,
  updated_at timestamptz NOT NULL DEFAULT now(),
  PRIMARY KEY (webhook_id, channel_id, key)
);

CREATE TABLE reminders (
  id         uuid PRIMARY KEY,
  user_id    uuid NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  channel_id uuid NOT NULL REFERENCES channels(id) ON DELETE CASCADE, -- direct channel with the reminder bot
  body       text NOT NULL,
  due_at     timestamptz NOT NULL,
  run_at     timestamptz NOT NULL,
  attempts   int NOT NULL DEFAULT 0,
  created_at timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX reminders_due ON reminders(run_at);

-- Messages waiting for a person's hourly email.
CREATE TABLE email_digest (
  id         bigserial PRIMARY KEY,
  user_id    uuid NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  message_id uuid NOT NULL REFERENCES messages(id) ON DELETE CASCADE,
  queued_at  timestamptz NOT NULL DEFAULT now(),
  sent_at    timestamptz,
  UNIQUE (user_id, message_id)
);
CREATE INDEX email_digest_pending ON email_digest(user_id) WHERE sent_at IS NULL;
