-- The newest reply of a thread, kept beside each person's place in it. "Threads with something new for me" and "my threads,
-- newest first" can then be answered from one small index instead of visiting every thread a person ever followed.
-- Triggers keep it right whoever writes, including a server that has not been upgraded yet.
ALTER TABLE threads_followed ADD COLUMN last_reply_seq bigint;  -- null until 0016 has filled it

CREATE FUNCTION thread_place_new() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN
  -- FOR SHARE waits for a reply that is being written, so that it is not missed.
  SELECT COALESCE(last_reply_seq, 0) INTO NEW.last_reply_seq FROM messages WHERE id = NEW.root_id FOR SHARE;
  RETURN NEW;
END $$;
CREATE TRIGGER thread_place_new BEFORE INSERT ON threads_followed FOR EACH ROW EXECUTE FUNCTION thread_place_new();

CREATE FUNCTION thread_replied() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN
  UPDATE threads_followed SET last_reply_seq = COALESCE(NEW.last_reply_seq, 0) WHERE root_id = NEW.id;
  RETURN NULL;
END $$;
CREATE TRIGGER thread_replied AFTER UPDATE OF last_reply_seq ON messages FOR EACH ROW
  WHEN (NEW.last_reply_seq IS DISTINCT FROM OLD.last_reply_seq) EXECUTE FUNCTION thread_replied();
