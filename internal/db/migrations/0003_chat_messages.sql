-- Indexes for the message read paths.
CREATE INDEX messages_timeline ON messages(channel_id, seq) WHERE (root_id IS NULL OR props ? 'broadcast') AND (deleted_at IS NULL OR reply_count > 0);
CREATE INDEX messages_attachments_trgm ON messages USING gin ((props->>'attachments') gin_trgm_ops) WHERE props ? 'attachments';
CREATE INDEX messages_burn_due ON messages(expires_at) WHERE burn_seconds IS NOT NULL AND NOT props ? 'cleared';
CREATE INDEX notification_message ON notification_queue(message_id);
