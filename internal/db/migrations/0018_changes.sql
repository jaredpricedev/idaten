-- One list of everything that happens in a channel, and who had read a message before its text was changed.
--
-- Changes share the number line of messages.seq. A new message is found by its own seq and needs no row here; every
-- other change takes the next number and leaves one row per channel, message and kind, moved up each time it happens
-- again. Triggers write the rows, so nothing that changes a message can forget to, a server that has not been upgraded
-- yet included. They run at commit, so a transaction does not take the publication lock any earlier than it did.

-- Nobody is publishing while the starting point is taken.
SELECT pg_advisory_xact_lock(727275);

CREATE TABLE message_changes (
  channel_id uuid NOT NULL,                              -- where it was seen; a message that moved has rows in both channels
  message_id uuid NOT NULL,                              -- no foreign key: "left" outlives an erased message
  kind       text NOT NULL CHECK (kind IN ('edited','updated','deleted','reactions','marked','arrived','left')), -- edited: the text. updated: what the server shows with it
  position   bigint NOT NULL,                            -- from message_seq, drawn under the publication lock
  root_id    uuid,                                       -- left only: the conversation it was in
  at         timestamptz NOT NULL,
  PRIMARY KEY (channel_id, message_id, kind)
);
CREATE INDEX message_changes_channel ON message_changes(channel_id, position);
CREATE INDEX message_changes_position ON message_changes(position);  -- the newest position, and what is old enough to go

-- Texts changed more than two minutes after they were posted, with the members who had read them by then.
CREATE TABLE message_edits (
  message_id uuid PRIMARY KEY REFERENCES messages(id) ON DELETE CASCADE,
  channel_id uuid NOT NULL,
  position   bigint NOT NULL,
  at         timestamptz NOT NULL,
  readers    uuid[] NOT NULL
);
CREATE INDEX message_edits_channel ON message_edits(channel_id, position);
ALTER TABLE channel_members ADD COLUMN edits_seen bigint NOT NULL DEFAULT 0;  -- edits up to this position are off my list

-- One row: every change after this position is still here. A reader from before it has to start again.
CREATE TABLE message_changes_start (
  one      boolean PRIMARY KEY DEFAULT true CHECK (one),
  position bigint NOT NULL
);

-- How far a member has read the conversation a message is in: their place in the thread if they follow it, else in the
-- channel, or in the thread if they opened it and got further there.
CREATE FUNCTION read_place(following boolean, thread bigint, channel bigint) RETURNS bigint LANGUAGE sql IMMUTABLE PARALLEL SAFE AS
$$ SELECT CASE WHEN following THEN thread ELSE GREATEST(thread, channel) END $$;

-- The only way a change gets its number. The lock is the one every publisher holds until its commit, so numbers become
-- visible in order: whoever has seen one can never be missing a lower one.
CREATE FUNCTION message_changed(ch uuid, msg uuid, what text, root uuid DEFAULT NULL) RETURNS bigint LANGUAGE plpgsql AS $$
DECLARE p bigint;
BEGIN
  PERFORM pg_advisory_xact_lock(727275);
  p := nextval('message_seq');
  INSERT INTO message_changes(channel_id, message_id, kind, position, root_id, at) VALUES (ch, msg, what, p, root, clock_timestamp())
    ON CONFLICT (channel_id, message_id, kind) DO UPDATE SET position = EXCLUDED.position, root_id = EXCLUDED.root_id, at = EXCLUDED.at;
  RETURN p;
END $$;

CREATE FUNCTION message_touched() RETURNS trigger LANGUAGE plpgsql AS $$
DECLARE p bigint;
BEGIN
  IF OLD.deleted_at IS NOT NULL THEN  -- nobody has been able to read it since
    RETURN NULL;
  END IF;
  IF TG_OP = 'DELETE' OR NEW.channel_id <> OLD.channel_id THEN
    DELETE FROM message_changes WHERE channel_id = OLD.channel_id AND message_id = OLD.id AND kind <> 'left';
    PERFORM message_changed(OLD.channel_id, OLD.id, 'left', OLD.root_id);
    IF TG_OP = 'DELETE' THEN
      RETURN NULL;
    END IF;
    DELETE FROM message_changes WHERE channel_id = NEW.channel_id AND message_id = NEW.id AND kind = 'left';
    UPDATE message_edits SET channel_id = NEW.channel_id WHERE message_id = NEW.id;
    PERFORM message_changed(NEW.channel_id, NEW.id, 'arrived');
    RETURN NULL;
  END IF;
  -- A burned message and removed spillage keep their place in the channel, without anything in them.
  IF NEW.deleted_at IS NOT NULL OR NEW.body = '' AND NEW.props IN ('{"cleared": true}', '{"dataRemoved": true}') THEN
    DELETE FROM message_edits WHERE message_id = NEW.id;
    PERFORM message_changed(NEW.channel_id, NEW.id, 'deleted');
    RETURN NULL;
  END IF;
  IF NEW.root_id IS DISTINCT FROM OLD.root_id OR NEW.props->'moved' IS DISTINCT FROM OLD.props->'moved' THEN
    PERFORM message_changed(NEW.channel_id, NEW.id, 'arrived');
    RETURN NULL;
  END IF;
  IF NEW.props->'mark' IS DISTINCT FROM OLD.props->'mark' OR NEW.props->'answered' IS DISTINCT FROM OLD.props->'answered' THEN
    PERFORM message_changed(NEW.channel_id, NEW.id, 'marked');
  END IF;
  IF NEW.body <> OLD.body THEN
    p := message_changed(NEW.channel_id, NEW.id, 'edited');
    IF now() - NEW.created_at > interval '2 minutes' THEN
      INSERT INTO message_edits(message_id, channel_id, position, at, readers)
        SELECT NEW.id, NEW.channel_id, p, clock_timestamp(), array_agg(m.user_id)
        FROM channel_members m LEFT JOIN threads_followed f ON f.root_id = NEW.root_id AND f.user_id = m.user_id
        WHERE m.channel_id = NEW.channel_id AND m.user_id <> NEW.user_id AND read_place(f.following, f.last_read_seq, m.last_read_seq) >= NEW.seq
        HAVING count(*) > 0
        ON CONFLICT (message_id) DO UPDATE SET position = EXCLUDED.position, at = EXCLUDED.at, readers = EXCLUDED.readers;
    END IF;
  ELSIF NEW.props - '{mark,answered,previews}'::text[] <> OLD.props - '{mark,answered,previews}'::text[] THEN  -- a link preview is not something a person changed
    PERFORM message_changed(NEW.channel_id, NEW.id, 'updated');
  END IF;
  RETURN NULL;
END $$;
-- Reply counts and pins are not in this list, so posting a reply does not come here.
CREATE CONSTRAINT TRIGGER message_touched AFTER UPDATE OF body, props, deleted_at, channel_id, root_id ON messages DEFERRABLE INITIALLY DEFERRED FOR EACH ROW
  WHEN ((OLD.body, OLD.props, OLD.deleted_at, OLD.channel_id, OLD.root_id) IS DISTINCT FROM (NEW.body, NEW.props, NEW.deleted_at, NEW.channel_id, NEW.root_id))
  EXECUTE FUNCTION message_touched();
CREATE CONSTRAINT TRIGGER message_erased AFTER DELETE ON messages DEFERRABLE INITIALLY DEFERRED FOR EACH ROW
  WHEN (OLD.deleted_at IS NULL) EXECUTE FUNCTION message_touched();

CREATE FUNCTION message_reacted() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
  PERFORM message_changed(m.channel_id, m.id, 'reactions') FROM messages m WHERE m.id = COALESCE(NEW.message_id, OLD.message_id) AND m.deleted_at IS NULL;
  RETURN NULL;
END $$;
-- An import writes reactions together with their messages, which are new anyway, and says so.
CREATE CONSTRAINT TRIGGER message_reacted AFTER INSERT OR DELETE ON reactions DEFERRABLE INITIALLY DEFERRED FOR EACH ROW
  WHEN (current_setting('muster.importing', true) IS DISTINCT FROM 'on') EXECUTE FUNCTION message_reacted();

-- Changes are known from here on.
INSERT INTO message_changes_start(position) SELECT CASE WHEN is_called THEN last_value ELSE 0 END FROM message_seq;
