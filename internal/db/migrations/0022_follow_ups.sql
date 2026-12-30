-- An ordinary bookmark has no target. A follow-up watches the root of a
-- thread, or the conversation for a top-level message in a one-to-one DM.
ALTER TABLE saved_messages ADD COLUMN reply_target uuid;
CREATE INDEX saved_reply_target ON saved_messages(reply_target) WHERE reply_target IS NOT NULL;
