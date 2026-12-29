-- Moved messages, decision and answer marks, read receipts, and channels shared by several teams.

-- The teams a channel is shared with, beside the one it belongs to (team_id). Empty for nearly every channel.
ALTER TABLE channels ADD COLUMN shared_team_ids uuid[] NOT NULL DEFAULT '{}';
CREATE INDEX channels_shared ON channels(id) WHERE shared_team_ids <> '{}';

-- Read receipts: null is off, otherwise only messages after this one show who has read them.
ALTER TABLE channels ADD COLUMN receipts_since bigint;

-- A mark lives in the message itself (props.mark), so reading a channel costs nothing extra; this finds them per channel.
CREATE INDEX messages_marked ON messages(channel_id, seq DESC) WHERE props ? 'mark';

CREATE TABLE message_moves (                              -- where a message was before, for legal holds, exports and audits
  id bigserial PRIMARY KEY, message_id uuid NOT NULL REFERENCES messages(id) ON DELETE CASCADE,
  from_channel uuid NOT NULL REFERENCES channels(id), to_channel uuid NOT NULL REFERENCES channels(id), from_root uuid,
  mover_id uuid REFERENCES users(id), at timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX message_moves_message ON message_moves(message_id);
CREATE INDEX message_moves_from ON message_moves(from_channel);

-- Moving a message out of a channel under legal hold must not end the hold on it. The signature stays the same, so a
-- server that has not been upgraded yet keeps moved messages too. ($3, because message_moves has a column named at.)
CREATE OR REPLACE FUNCTION msg_held(ch uuid, author uuid, at timestamptz) RETURNS boolean LANGUAGE sql STABLE AS $$
  SELECT EXISTS(SELECT 1 FROM legal_holds h WHERE h.released_at IS NULL
    AND (h.starts_at IS NULL OR at >= h.starts_at) AND (h.ends_at IS NULL OR at <= h.ends_at)
    AND (author = ANY(h.user_ids) OR ch = ANY(h.channel_ids)
      OR EXISTS(SELECT 1 FROM channels c JOIN channel_members m ON m.channel_id = c.id
                WHERE c.id = ch AND c.team_id IS NULL AND m.user_id = ANY(h.user_ids))
      OR EXISTS(SELECT 1 FROM messages g JOIN message_moves v ON v.message_id = g.id JOIN channels c ON c.id = v.from_channel
                WHERE g.created_at = $3 AND g.channel_id = $1 AND g.user_id = $2
                AND (v.from_channel = ANY(h.channel_ids) OR c.team_id IS NULL AND EXISTS(SELECT 1 FROM channel_members m WHERE m.channel_id = c.id AND m.user_id = ANY(h.user_ids))))))
$$;
