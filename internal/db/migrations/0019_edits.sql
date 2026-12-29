-- Changed texts without a list of readers. 0018 wrote down with every edit who had read the message, 80 KB in a channel of
-- five thousand, gathered while everybody who publishes was waiting. This keeps at most 20 numbers per membership.
SELECT pg_advisory_xact_lock(727275);
DROP TABLE message_edits;
ALTER TABLE channel_members DROP COLUMN edits_seen;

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

CREATE OR REPLACE FUNCTION message_touched() RETURNS trigger LANGUAGE plpgsql AS $$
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

-- Whatever happens to a reaction is a change, also on a message that was deleted a moment earlier.
CREATE OR REPLACE FUNCTION message_reacted() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
  PERFORM message_changed(m.channel_id, m.id, 'reactions') FROM messages m WHERE m.id = COALESCE(NEW.message_id, OLD.message_id);
  RETURN NULL;
END $$;

-- The changed texts a member of a channel had read before and has not seen since, by their place in the channel.
CREATE FUNCTION unseen_edits(ch uuid, who uuid, place bigint, checked bigint, noted bigint[]) RETURNS SETOF message_edits LANGUAGE sql STABLE ROWS 1 AS $$
  SELECT e.* FROM message_edits e LEFT JOIN threads_followed f ON f.root_id = e.root_id AND f.user_id = who
    WHERE e.channel_id = ch AND e.position = ANY(noted) AND e.seq <= read_place(f.following, f.last_read_seq, place)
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
