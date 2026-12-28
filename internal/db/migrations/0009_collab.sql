-- The socket a call participant is signalling from. Set by call.alive, so peers on any pod can address it.
ALTER TABLE call_participants ADD COLUMN IF NOT EXISTS conn_id uuid;
