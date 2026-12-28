package admin

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"slices"
	"strings"

	"muster/internal/core"
)

type copyRef struct {
	MessageID core.ID `json:"messageId"`
	ChannelID core.ID `json:"channelId"`
}

// minCopy is the shortest removed text worth searching for elsewhere; shorter strings match by chance.
const minCopy = 8

// removeSpillage destroys one message's content everywhere this server holds it: the message, its history, the event
// log, queued notifications and webhook deliveries, things made from it, and its files. A tombstone and an audit entry
// with a hash of the removed text remain.
func (s *service) removeSpillage(c *core.Ctx) error {
	id, err := c.ParamID("messageId")
	if err != nil {
		return err
	}
	var in struct {
		Reason       string `json:"reason"`
		OverrideHold bool   `json:"overrideHold"`
	}
	if err := c.Bind(&in); err != nil {
		return err
	}
	if in.Reason = strings.TrimSpace(in.Reason); in.Reason == "" {
		return core.Invalid("reason", "Say why this content is being removed, such as the incident number.")
	}
	ctx := c.Context()
	var gone []doomedFile
	var copies []copyRef
	var channel core.ID
	var hash string
	var held bool
	err = s.app.Tx(ctx, func(tx *core.Tx) error {
		if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock_shared($1)`, holdLock); err != nil {
			return err
		}
		var body string
		err := tx.QueryRow(ctx, `SELECT channel_id,body,msg_held(channel_id,user_id,created_at) FROM messages WHERE id=$1 FOR UPDATE`, id).Scan(&channel, &body, &held)
		if core.IsNoRows(err) {
			return core.NotFound("That message")
		}
		if err != nil {
			return err
		}
		if held && !in.OverrideHold {
			return core.Conflict("A legal hold covers this message. To remove it anyway, send overrideHold with a reason, after checking with whoever placed the hold.")
		}
		old, err := collect(ctx, tx, scalar[string], `SELECT body FROM message_revisions WHERE message_id=$1 ORDER BY created_at`, id)
		if err != nil {
			return err
		}
		// Every distinct text the message has had; the hash is of the latest non-empty one.
		var texts []string
		for _, t := range append(old, body) {
			if t != "" && !slices.Contains(texts, t) {
				texts = append(texts, t)
			}
		}
		if len(texts) > 0 {
			sum := sha256.Sum256([]byte(texts[len(texts)-1]))
			hash = hex.EncodeToString(sum[:])
		}
		needles := []string{id.String()} // matched against JSON text
		var long []string
		for _, t := range texts {
			if len(t) >= minCopy {
				long = append(long, t)
				b, _ := json.Marshal(t)
				needles = append(needles, string(b[1:len(b)-1]))
			}
		}

		if gone, err = retireFiles(ctx, tx, `f.message_id=ANY($1)`, []core.ID{id}); err != nil {
			return err
		}
		exec := func(sql string, args ...any) error {
			_, err := tx.Exec(ctx, sql, args...)
			return err
		}
		if err := exec(`UPDATE messages SET body='',props='{"dataRemoved":true}',pinned_at=NULL,pinned_by=NULL,persistent=false,edited_at=now() WHERE id=$1`, id); err != nil {
			return err
		}
		if err := exec(`DELETE FROM message_revisions WHERE message_id=$1`, id); err != nil {
			return err
		}
		// jsonb renders text with the same escapes as encoding/json apart from <, > and &, so match both forms.
		for _, t := range long {
			needles = append(needles, pgEscape(t))
		}
		if err := exec(`DELETE FROM events e WHERE EXISTS(SELECT 1 FROM unnest($1::text[]) n WHERE strpos(e.data::text,n)>0)`, needles); err != nil {
			return err
		}
		if err := exec(`UPDATE notification_queue q SET payload='{}', done_at=COALESCE(done_at,now()), outcome=CASE WHEN done_at IS NULL THEN 'removed' ELSE outcome END
			WHERE q.message_id=$1 OR EXISTS(SELECT 1 FROM unnest($2::text[]) n WHERE strpos(q.payload::text,n)>0)`, id, needles); err != nil {
			return err
		}
		if err := exec(`DELETE FROM webhook_deliveries w WHERE EXISTS(SELECT 1 FROM unnest($1::text[]) n WHERE strpos(w.payload::text,n)>0)`, needles); err != nil {
			return err
		}
		boards, err := collect(ctx, tx, scalar[core.ID], `UPDATE cards SET title='[removed]',body='',version=version+1,updated_at=now() WHERE message_id=$1 RETURNING board_id`, id)
		if err != nil {
			return err
		}
		if err := exec(`UPDATE run_events SET text='' WHERE message_id=$1`, id); err != nil {
			return err
		}
		if len(long) > 0 {
			// Unsent text holding the same words would put them straight back.
			for _, q := range []string{
				`DELETE FROM drafts d WHERE EXISTS(SELECT 1 FROM unnest($1::text[]) t WHERE strpos(d.body,t)>0)`,
				`DELETE FROM scheduled_messages d WHERE EXISTS(SELECT 1 FROM unnest($1::text[]) t WHERE strpos(d.body,t)>0)`,
			} {
				if err := exec(q, long); err != nil {
					return err
				}
			}
		}
		// Forwards and quotes: props that carry the text and point here are scrubbed. Other messages that repeat the text
		// are reported for the officer to judge; removing someone else's message is their decision.
		quoting, err := collect(ctx, tx, scalar[core.ID], `UPDATE messages m SET props=(SELECT COALESCE(jsonb_object_agg(p.key,p.value),'{}') FROM jsonb_each(m.props) p
				WHERE NOT EXISTS(SELECT 1 FROM unnest($2::text[]) n WHERE strpos(p.value::text,n)>0)) || '{"dataRemoved":true}'
			WHERE m.id<>$1 AND strpos(m.props::text,$3)>0 AND EXISTS(SELECT 1 FROM unnest($2::text[]) n WHERE strpos(m.props::text,n)>0) RETURNING m.id`, id, needles[1:], id.String())
		if err != nil {
			return err
		}
		if len(long) > 0 {
			copies, err = collect(ctx, tx, func(r *copyRef) []any { return []any{&r.MessageID, &r.ChannelID} },
				`SELECT m.id,m.channel_id FROM messages m WHERE m.id<>$1 AND (EXISTS(SELECT 1 FROM unnest($2::text[]) t WHERE strpos(m.body,t)>0)
				 OR EXISTS(SELECT 1 FROM message_revisions v, unnest($2::text[]) t WHERE v.message_id=m.id AND strpos(v.body,t)>0)) ORDER BY m.seq LIMIT 100`, id, long)
			if err != nil {
				return err
			}
		}
		if err := emitUpdated(ctx, tx, append([]core.ID{id}, quoting...)); err != nil {
			return err
		}
		for _, b := range boards {
			var teamID core.ID
			if err := tx.QueryRow(ctx, `SELECT team_id FROM boards WHERE id=$1`, b).Scan(&teamID); err != nil {
				return err
			}
			if err := tx.Emit(ctx, core.ToTeam(teamID), "board.changed", map[string]any{"boardId": b}); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		if held && !in.OverrideHold {
			s.app.Audit(c, "spillage.refused", "message", id.String(), map[string]any{"reason": in.Reason, "legalHold": true}, "denied")
		}
		return err
	}
	failed := s.removeBlobs(ctx, gone)
	outcome := ""
	if failed > 0 {
		outcome = "failure"
	}
	s.app.Audit(c, "spillage.removed", "message", id.String(), map[string]any{"reason": in.Reason, "channelId": channel, "sha256": hash,
		"files": len(gone), "filesPending": failed, "legalHoldOverridden": held, "possibleCopies": copies}, outcome)
	if failed > 0 {
		return core.Unavailable("The message was removed, but %d stored file(s) could not be deleted yet. The server retries automatically; check storage health.", failed)
	}
	if len(copies) > 0 {
		return c.OK(map[string]any{"possibleCopies": copies})
	}
	return c.NoContent()
}

// pgEscape writes a string the way Postgres prints it inside jsonb.
func pgEscape(s string) string {
	return strings.NewReplacer(`\`, `\\`, `"`, `\"`, "\b", `\b`, "\f", `\f`, "\n", `\n`, "\r", `\r`, "\t", `\t`).Replace(s)
}
