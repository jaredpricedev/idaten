-- Who has an alert, and who is on call. Additive: the previous server version ignores all of it.

-- One row per alert message. The row is the truth; props.alert on the message is a copy written in the same transaction,
-- so showing a channel needs no join.
CREATE TABLE alerts (
  message_id     uuid PRIMARY KEY REFERENCES messages(id) ON DELETE CASCADE,
  channel_id     uuid NOT NULL REFERENCES channels(id) ON DELETE CASCADE,
  state          text NOT NULL DEFAULT 'firing' CHECK (state IN ('firing','resolved')),
  owner_id       uuid REFERENCES users(id) ON DELETE SET NULL,
  taken_at       timestamptz,                                          -- since when the owner has had it
  first_taken_at timestamptz,                                          -- when anybody first took it
  oncall_id      uuid REFERENCES users(id) ON DELETE SET NULL,         -- who was told because they were on call
  fired_at       timestamptz NOT NULL DEFAULT now(),
  resolved_at    timestamptz
);
CREATE INDEX alerts_channel ON alerts(channel_id, state, fired_at DESC);

CREATE TABLE alert_events (
  id         bigserial PRIMARY KEY,
  message_id uuid NOT NULL REFERENCES alerts(message_id) ON DELETE CASCADE,
  actor_id   uuid NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  action     text NOT NULL CHECK (action IN ('took','handed','released')),
  user_id    uuid REFERENCES users(id) ON DELETE CASCADE,              -- who it went to
  at         timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX alert_events_message ON alert_events(message_id, id);
CREATE INDEX webhook_alerts_message ON webhook_alerts(message_id);

CREATE TABLE channel_rotas (
  channel_id uuid PRIMARY KEY REFERENCES channels(id) ON DELETE CASCADE,
  user_ids   uuid[] NOT NULL,
  turn_days  int NOT NULL CHECK (turn_days BETWEEN 1 AND 28),
  starts_on  date NOT NULL,      -- the first turn begins on this day
  change_at  text NOT NULL,      -- HH:MM on the wall clock of timezone
  timezone   text NOT NULL
);
CREATE TABLE channel_rota_swaps (
  id         uuid PRIMARY KEY,
  channel_id uuid NOT NULL REFERENCES channel_rotas(channel_id) ON DELETE CASCADE,
  user_id    uuid NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  starts_at  timestamptz NOT NULL,
  ends_at    timestamptz NOT NULL CHECK (ends_at > starts_at),
  created_at timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX channel_rota_swaps_channel ON channel_rota_swaps(channel_id, ends_at);

-- Alerts that are firing now can be taken without waiting for their next notification. webhook_alerts holds only those.
-- A Flux object is tracked while it is progressing too; only a failing one (red) is an alert.
INSERT INTO alerts(message_id, channel_id, fired_at)
  SELECT m.id, m.channel_id, m.created_at FROM webhook_alerts w JOIN messages m ON m.id=w.message_id AND m.deleted_at IS NULL
  WHERE w.key NOT LIKE 'flux:%' OR m.props->'attachments'->0->>'color'='#d32f2f'
  ON CONFLICT DO NOTHING;
UPDATE messages m SET props = m.props || jsonb_build_object('alert', jsonb_build_object('state','firing','owner',NULL,'takenAt',NULL,'firstTakenAt',NULL,'firedAt',m.created_at,'resolvedAt',NULL))
  FROM alerts a WHERE a.message_id=m.id;
