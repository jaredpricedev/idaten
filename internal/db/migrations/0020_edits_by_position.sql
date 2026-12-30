-- The same answer as in 0018, found by the noted positions through the index: 0.5 ms for 200 channels with nothing to see.
CREATE OR REPLACE FUNCTION unseen_edits(ch uuid, who uuid, place bigint, checked bigint, noted bigint[]) RETURNS SETOF message_edits LANGUAGE sql STABLE ROWS 1 AS $$
  SELECT e.* FROM unnest(noted) n JOIN message_edits e ON e.channel_id = ch AND e.position = n LEFT JOIN threads_followed f ON f.root_id = e.root_id AND f.user_id = who
    WHERE e.seq <= read_place(f.following, f.last_read_seq, place)
  UNION ALL
  SELECT e.* FROM message_edits e LEFT JOIN threads_followed f ON f.root_id = e.root_id AND f.user_id = who
    WHERE e.channel_id = ch AND e.position > checked AND e.position > COALESCE(f.edits_checked, 0) AND e.position <> ALL(noted)
    AND e.user_id <> who AND e.seq <= read_place(f.following, f.last_read_seq, place)
$$;
