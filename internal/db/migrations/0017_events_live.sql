-- live
-- Deleting a message takes its text out of the events kept for reconnecting windows. Without this index that read the
-- whole day's log, 34 ms at 95,000 events, while everybody who posted waited behind it.
DROP INDEX CONCURRENTLY IF EXISTS events_message;
CREATE INDEX CONCURRENTLY events_message ON events((data->'message'->>'id')) WHERE type IN ('message.new','message.updated','reminder');
