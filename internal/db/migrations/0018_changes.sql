-- One list of everything that happens in a channel, and the texts that were changed after somebody had read them.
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

-- Texts changed more than two minutes after they were posted. Nothing is kept per reader here, so an edit costs the same
-- in a channel of five thousand as in one of five.
CREATE TABLE message_edits (
  message_id uuid PRIMARY KEY REFERENCES messages(id) ON DELETE CASCADE,
  channel_id uuid NOT NULL,
  root_id    uuid,
  user_id    uuid NOT NULL,                              -- the author
  seq        bigint NOT NULL,                            -- of the message
  position   bigint NOT NULL,                            -- of the change
  at         timestamptz NOT NULL
);
CREATE INDEX message_edits_channel ON message_edits(channel_id, position);
CREATE INDEX message_edits_root ON message_edits(root_id, position) WHERE root_id IS NOT NULL;

-- Whether I had read a message before it was changed can be told only while my place is where it was at the time. So each
-- time a place moves, the changes since the last time are judged by the old place, and the newest 20 I have not seen
-- are noted with my membership. Changes after edits_checked are judged by the place as it is.
ALTER TABLE channel_members ADD COLUMN edits_checked bigint NOT NULL DEFAULT 0, ADD COLUMN edits_unseen bigint[] NOT NULL DEFAULT '{}';
ALTER TABLE threads_followed ADD COLUMN edits_checked bigint NOT NULL DEFAULT 0;  -- the same for the replies of one thread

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
    DELETE FROM message_edits WHERE message_id = NEW.id;  -- nobody has read it where it is now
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
    DELETE FROM message_edits WHERE message_id = NEW.id;
    PERFORM message_changed(NEW.channel_id, NEW.id, 'arrived');
    RETURN NULL;
  END IF;
  IF NEW.props->'mark' IS DISTINCT FROM OLD.props->'mark' OR NEW.props->'answered' IS DISTINCT FROM OLD.props->'answered' THEN
    PERFORM message_changed(NEW.channel_id, NEW.id, 'marked');
  END IF;
  IF NEW.body <> OLD.body THEN
    p := message_changed(NEW.channel_id, NEW.id, 'edited');
    IF now() - NEW.created_at > interval '2 minutes' THEN
      INSERT INTO message_edits(message_id, channel_id, root_id, user_id, seq, position, at) VALUES (NEW.id, NEW.channel_id, NEW.root_id, NEW.user_id, NEW.seq, p, clock_timestamp())
        ON CONFLICT (message_id) DO UPDATE SET position = EXCLUDED.position, at = EXCLUDED.at;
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

-- Whatever happens to a reaction is a change, also on a message that was deleted a moment earlier.
CREATE FUNCTION message_reacted() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
  PERFORM message_changed(m.channel_id, m.id, 'reactions') FROM messages m WHERE m.id = COALESCE(NEW.message_id, OLD.message_id);
  RETURN NULL;
END $$;
-- An import writes reactions together with their messages, which are new anyway, and says so.
CREATE CONSTRAINT TRIGGER message_reacted AFTER INSERT OR DELETE ON reactions DEFERRABLE INITIALLY DEFERRED FOR EACH ROW
  WHEN (current_setting('muster.importing', true) IS DISTINCT FROM 'on') EXECUTE FUNCTION message_reacted();

-- The changed texts a member of a channel had read before and has not seen since, by their place in the channel.
CREATE FUNCTION unseen_edits(ch uuid, who uuid, place bigint, checked bigint, noted bigint[]) RETURNS SETOF message_edits LANGUAGE sql STABLE ROWS 1 AS $$
  SELECT e.* FROM unnest(noted) n JOIN message_edits e ON e.channel_id = ch AND e.position = n LEFT JOIN threads_followed f ON f.root_id = e.root_id AND f.user_id = who
    WHERE e.seq <= read_place(f.following, f.last_read_seq, place)
  UNION ALL
  SELECT e.* FROM message_edits e LEFT JOIN threads_followed f ON f.root_id = e.root_id AND f.user_id = who
    WHERE e.channel_id = ch AND e.position > checked AND e.position > COALESCE(f.edits_checked, 0) AND e.position <> ALL(noted)
    AND e.user_id <> who AND e.seq <= read_place(f.following, f.last_read_seq, place)
$$;

CREATE FUNCTION channel_place_moved() RETURNS trigger LANGUAGE plpgsql AS $$
DECLARE newest bigint;
BEGIN
  SELECT max(position) INTO newest FROM message_edits WHERE channel_id = NEW.channel_id AND position > NEW.edits_checked;
  IF TG_OP = 'INSERT' THEN  -- whoever joins has read nothing that was changed before
    NEW.edits_checked := COALESCE(newest, 0);
  ELSIF newest IS NOT NULL OR NEW.edits_unseen <> '{}' THEN
    NEW.edits_unseen := ARRAY(SELECT position FROM unseen_edits(NEW.channel_id, NEW.user_id, OLD.last_read_seq, OLD.edits_checked, OLD.edits_unseen) ORDER BY position DESC LIMIT 20);
    NEW.edits_checked := GREATEST(NEW.edits_checked, newest);
  END IF;
  RETURN NEW;
END $$;
CREATE TRIGGER channel_place_new BEFORE INSERT ON channel_members FOR EACH ROW EXECUTE FUNCTION channel_place_moved();
CREATE TRIGGER channel_place_moved BEFORE UPDATE OF last_read_seq ON channel_members FOR EACH ROW
  WHEN (OLD.last_read_seq <> NEW.last_read_seq) EXECUTE FUNCTION channel_place_moved();

-- The same for the replies of one thread. OLD is empty for a first place in it: until then the one in the channel counted.
CREATE FUNCTION thread_place_moved() RETURNS trigger LANGUAGE plpgsql AS $$
DECLARE newest bigint;
BEGIN
  SELECT max(position) INTO newest FROM message_edits WHERE root_id = NEW.root_id;
  IF newest IS NULL THEN  -- nearly always
    RETURN NEW;
  END IF;
  UPDATE channel_members m SET edits_unseen = ARRAY(SELECT position FROM (
      SELECT e.position FROM message_edits e WHERE e.channel_id = m.channel_id AND e.position = ANY(m.edits_unseen)
        AND (e.root_id IS DISTINCT FROM NEW.root_id OR e.seq <= read_place(OLD.following, OLD.last_read_seq, m.last_read_seq))
      UNION ALL
      SELECT e.position FROM message_edits e WHERE e.root_id = NEW.root_id AND e.position > GREATEST(m.edits_checked, OLD.edits_checked) AND e.position <> ALL(m.edits_unseen)
        AND e.user_id <> m.user_id AND e.seq <= read_place(OLD.following, OLD.last_read_seq, m.last_read_seq)) x ORDER BY position DESC LIMIT 20)
    FROM messages r WHERE r.id = NEW.root_id AND m.channel_id = r.channel_id AND m.user_id = NEW.user_id
    AND (m.edits_unseen <> '{}' OR newest > GREATEST(m.edits_checked, OLD.edits_checked));
  IF TG_OP = 'INSERT' THEN
    UPDATE threads_followed SET edits_checked = newest WHERE root_id = NEW.root_id AND user_id = NEW.user_id;
  ELSE
    NEW.edits_checked := GREATEST(NEW.edits_checked, newest);
  END IF;
  RETURN NEW;
END $$;
CREATE TRIGGER thread_place_first AFTER INSERT ON threads_followed FOR EACH ROW EXECUTE FUNCTION thread_place_moved();
CREATE TRIGGER thread_place_moved BEFORE UPDATE OF last_read_seq, following ON threads_followed FOR EACH ROW
  WHEN (OLD.last_read_seq <> NEW.last_read_seq OR OLD.following <> NEW.following) EXECUTE FUNCTION thread_place_moved();

-- Changes are known from here on.
INSERT INTO message_changes_start(position) SELECT CASE WHEN is_called THEN last_value ELSE 0 END FROM message_seq;
