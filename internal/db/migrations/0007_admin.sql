-- Administration and compliance.

-- True when an unreleased legal hold covers content written by author in channel ch at time at.
-- A hold on a person also covers the direct and group messages they belong to, so conversations stay whole.
-- Anything that destroys content must check this first.
CREATE FUNCTION msg_held(ch uuid, author uuid, at timestamptz) RETURNS boolean LANGUAGE sql STABLE AS $$
  SELECT EXISTS(SELECT 1 FROM legal_holds h WHERE h.released_at IS NULL
    AND (h.starts_at IS NULL OR at >= h.starts_at) AND (h.ends_at IS NULL OR at <= h.ends_at)
    AND (author = ANY(h.user_ids) OR ch = ANY(h.channel_ids)
      OR EXISTS(SELECT 1 FROM channels c JOIN channel_members m ON m.channel_id = c.id
                WHERE c.id = ch AND c.team_id IS NULL AND m.user_id = ANY(h.user_ids))))
$$;

ALTER TABLE compliance_exports ADD COLUMN claim uuid;
ALTER TABLE compliance_exports ADD COLUMN attempts int NOT NULL DEFAULT 0;

-- Parsed posts waiting to be inserted in time order by `muster import`. Emptied when an import finishes.
CREATE UNLOGGED TABLE import_stage (
  source   text NOT NULL,
  ord      bigint NOT NULL,
  root_ord bigint,
  sort_at  bigint NOT NULL,
  base     text NOT NULL,
  hash     text NOT NULL,
  key      text,
  data     jsonb NOT NULL,
  PRIMARY KEY (source, ord)
);
CREATE INDEX import_stage_order ON import_stage(source, sort_at, ord);

CREATE INDEX messages_deleted ON messages(deleted_at) WHERE deleted_at IS NOT NULL;
CREATE INDEX message_revisions_age ON message_revisions(created_at);
