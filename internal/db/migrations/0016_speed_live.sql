-- live
-- Runs beside a server that is in use: indexes are built without blocking writes, and rows are filled in small batches.

-- repeat
UPDATE threads_followed f SET last_reply_seq = COALESCE(m.last_reply_seq, 0) FROM messages m
  WHERE m.id = f.root_id AND (f.root_id, f.user_id) IN (SELECT root_id, user_id FROM threads_followed WHERE last_reply_seq IS NULL LIMIT 5000 FOR UPDATE SKIP LOCKED);

DROP INDEX CONCURRENTLY IF EXISTS threads_followed_recent;
CREATE INDEX CONCURRENTLY threads_followed_recent ON threads_followed(user_id, last_reply_seq DESC) WHERE following AND last_reply_seq > 0;

DROP INDEX CONCURRENTLY IF EXISTS threads_followed_new;
CREATE INDEX CONCURRENTLY threads_followed_new ON threads_followed(user_id, last_reply_seq DESC) WHERE following AND last_reply_seq > last_read_seq;

-- Messages that ask for an acknowledgement are few; Catch up starts from them instead of from everything I was ever mentioned in.
DROP INDEX CONCURRENTLY IF EXISTS messages_ack;
CREATE INDEX CONCURRENTLY messages_ack ON messages(created_at) WHERE ack_requested AND deleted_at IS NULL;

-- A decision or answer mark lives in the message itself (props.mark), so reading a channel costs nothing extra; this finds them per channel.
DROP INDEX CONCURRENTLY IF EXISTS messages_marked;
CREATE INDEX CONCURRENTLY messages_marked ON messages(channel_id, seq DESC) WHERE props ? 'mark';

-- My work and Catch up look for the open cards with one person's name on them.
DROP INDEX CONCURRENTLY IF EXISTS cards_assignee;
CREATE INDEX CONCURRENTLY cards_assignee ON cards(assignee_id) WHERE done_at IS NULL;
