package admin

import (
	"context"
	"errors"
	"time"

	"idaten/internal/core"
)

// Retention policy, most specific first: channel, else team, else the global setting; none means keep.
// Nothing covered by msg_held is ever removed: not the message, its history, its files, nor audit entries.

const (
	purgeBatch = 200
	runBudget  = 2 * time.Minute // a large backlog is worked off over several runs
)

type channelPolicy struct {
	id   core.ID
	days int
}

// channelPolicies lists the channels whose messages expire. $1 is the global setting.
const channelPolicies = `SELECT c.id, COALESCE(NULLIF(c.retention_days,0), NULLIF(t.retention_days,0), $1::int) AS days
 FROM channels c LEFT JOIN teams t ON t.id=c.team_id`

func ago(days int) time.Time { return time.Now().Add(-time.Duration(days) * 24 * time.Hour) }

func (s *service) retention(ctx context.Context) error {
	s.app.DropSettings() // never purge on a stale, shorter policy
	set, err := load(ctx, s.app)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, runBudget+time.Minute)
	defer cancel()
	stop := time.Now().Add(runBudget)
	r := set.Retention
	var total purged

	policies, err := collect(ctx, s.app.DB, func(p *channelPolicy) []any { return []any{&p.id, &p.days} },
		`SELECT id,days FROM (`+channelPolicies+`) p WHERE days IS NOT NULL ORDER BY id`, r.MessageDays)
	if err != nil {
		return err
	}
	var errs []error
	for _, p := range policies {
		if time.Now().After(stop) {
			break
		}
		cutoff := ago(p.days)
		// Replies first, so a thread whose messages have all expired goes in one pass. A root with any reply left stays.
		for _, which := range []string{`m.root_id IS NOT NULL`, `m.root_id IS NULL AND NOT EXISTS(SELECT 1 FROM messages x WHERE x.root_id=m.id)`} {
			n, err := s.purgeWhere(ctx, stop, `m.channel_id=$1 AND m.created_at<$2 AND `+which, p.id, cutoff)
			total.add(n)
			errs = append(errs, err)
		}
	}

	// Messages their author or an admin deleted, once the grace period is over.
	cutoff := ago(r.PurgeDeletedDays)
	n, err := s.purgeWhere(ctx, stop, `m.deleted_at<$1 AND NOT EXISTS(SELECT 1 FROM messages x WHERE x.root_id=m.id)`, cutoff)
	total.add(n)
	errs = append(errs, err)
	n, err = s.scrubDeletedRoots(ctx, stop, cutoff)
	total.add(n)
	errs = append(errs, err)
	for time.Now().Before(stop) {
		tag, err := s.app.DB.Exec(ctx, `DELETE FROM message_revisions WHERE id IN (
			SELECT v.id FROM message_revisions v JOIN messages m ON m.id=v.message_id
			WHERE v.created_at<$1 AND NOT msg_held(m.channel_id,m.user_id,m.created_at) LIMIT 1000)`, cutoff)
		if err != nil {
			errs = append(errs, err)
			break
		}
		total.revisions += tag.RowsAffected()
		if tag.RowsAffected() < 1000 {
			break
		}
	}
	if r.FileDays != nil {
		n, err := s.purgeFiles(ctx, stop, ago(*r.FileDays))
		total.add(n)
		errs = append(errs, err)
	}
	if r.AuditDays != nil {
		for time.Now().Before(stop) {
			var n int64
			err := s.app.Tx(ctx, func(tx *core.Tx) error {
				// A trigger refuses deletes from the audit log unless this transaction says it is the retention job.
				if _, err := tx.Exec(ctx, `SELECT set_config('idaten.audit_retention','on',true)`); err != nil {
					return err
				}
				tag, err := tx.Exec(ctx, `DELETE FROM audit_log WHERE id IN (
					SELECT a.id FROM audit_log a WHERE a.at<$1 AND NOT EXISTS(SELECT 1 FROM legal_holds h WHERE h.released_at IS NULL
						AND a.actor_id=ANY(h.user_ids) AND (h.starts_at IS NULL OR a.at>=h.starts_at) AND (h.ends_at IS NULL OR a.at<=h.ends_at))
					ORDER BY a.id LIMIT 5000)`, ago(*r.AuditDays))
				n = tag.RowsAffected()
				return err
			})
			if err != nil {
				errs = append(errs, err)
				break
			}
			total.audit += n
			if n < 5000 {
				break
			}
		}
	}
	if total != (purged{}) {
		s.app.Audit(nil, "retention.purged", "system", "", map[string]any{"messages": total.messages, "files": total.files, "revisions": total.revisions, "auditEntries": total.audit}, "")
	}
	return errors.Join(errs...)
}

type purged struct{ messages, files, revisions, audit int64 }

func (p *purged) add(o purged) {
	p.messages += o.messages
	p.files += o.files
	p.revisions += o.revisions
	p.audit += o.audit
}

type doomedFile struct {
	id  core.ID
	key string
}

func (f *doomedFile) dest() []any { return []any{&f.id, &f.key} }

// purgeWhere deletes unheld messages matching cond, in small transactions, walking forward by seq.
func (s *service) purgeWhere(ctx context.Context, stop time.Time, cond string, args ...any) (purged, error) {
	var total purged
	var after int64
	for time.Now().Before(stop) {
		type row struct {
			id, channel, root core.ID
			seq               int64
		}
		var batch []row
		var gone []doomedFile
		err := s.app.Tx(ctx, func(tx *core.Tx) error {
			if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock_shared($1)`, holdLock); err != nil {
				return err
			}
			var err error
			n := len(args)
			batch, err = collect(ctx, tx, func(r *row) []any { return []any{&r.id, &r.channel, &r.root, &r.seq} },
				`SELECT m.id,m.channel_id,m.root_id,m.seq FROM messages m WHERE `+cond+` AND m.seq>$`+itoa(int64(n+1))+
					` AND NOT msg_held(m.channel_id,m.user_id,m.created_at) ORDER BY m.seq LIMIT `+itoa(purgeBatch)+` FOR UPDATE OF m SKIP LOCKED`, append(args[:n:n], after)...)
			if err != nil || len(batch) == 0 {
				return err
			}
			ids := make([]core.ID, len(batch))
			roots := []core.ID{}
			for i, r := range batch {
				ids[i] = r.id
				if !r.root.IsZero() {
					roots = append(roots, r.root)
				}
			}
			// Files go with their message. A file shared with a live row keeps its bytes.
			if gone, err = retireFiles(ctx, tx, `f.message_id=ANY($1)`, ids); err != nil {
				return err
			}
			// A run or call may name these ids without a foreign key; only rows with one are cleaned by cascade.
			if _, err := tx.Exec(ctx, `DELETE FROM messages WHERE id=ANY($1)`, ids); err != nil {
				return err
			}
			if err := recountThreads(ctx, tx, roots); err != nil {
				return err
			}
			for _, r := range batch {
				if err := tx.Emit(ctx, core.ToChannel(r.channel), "message.deleted", map[string]any{"id": r.id, "channelId": r.channel, "rootId": r.root}); err != nil {
					return err
				}
			}
			return nil
		})
		if err != nil {
			return total, err
		}
		s.removeBlobs(ctx, gone)
		total.messages += int64(len(batch))
		total.files += int64(len(gone))
		if len(batch) < purgeBatch {
			break
		}
		after = batch[len(batch)-1].seq
	}
	return total, nil
}

// scrubDeletedRoots empties deleted thread roots that must stay because replies hang from them.
func (s *service) scrubDeletedRoots(ctx context.Context, stop time.Time, cutoff time.Time) (purged, error) {
	var total purged
	for time.Now().Before(stop) {
		var ids []core.ID
		var gone []doomedFile
		err := s.app.Tx(ctx, func(tx *core.Tx) error {
			if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock_shared($1)`, holdLock); err != nil {
				return err
			}
			var err error
			ids, err = collect(ctx, tx, scalar[core.ID], `SELECT m.id FROM messages m WHERE m.deleted_at<$1 AND (m.body<>'' OR m.props<>'{}'
				OR EXISTS(SELECT 1 FROM files f WHERE f.message_id=m.id AND f.deleted_at IS NULL))
				AND NOT msg_held(m.channel_id,m.user_id,m.created_at) LIMIT `+itoa(purgeBatch)+` FOR UPDATE OF m SKIP LOCKED`, cutoff)
			if err != nil || len(ids) == 0 {
				return err
			}
			if gone, err = retireFiles(ctx, tx, `f.message_id=ANY($1)`, ids); err != nil {
				return err
			}
			_, err = tx.Exec(ctx, `UPDATE messages SET body='',props='{}' WHERE id=ANY($1)`, ids)
			return err
		})
		if err != nil {
			return total, err
		}
		s.removeBlobs(ctx, gone)
		total.messages += int64(len(ids))
		total.files += int64(len(gone))
		if len(ids) < purgeBatch {
			break
		}
	}
	return total, nil
}

// expiredFile selects attachments past the file age limit that neither a hold nor a bookmark keeps.
const expiredFile = `f.deleted_at IS NULL AND f.purpose='message' AND f.created_at<$1
 AND NOT msg_held(f.channel_id,f.user_id,f.created_at)
 AND NOT EXISTS(SELECT 1 FROM messages m WHERE m.id=f.message_id AND msg_held(m.channel_id,m.user_id,m.created_at))
 AND NOT EXISTS(SELECT 1 FROM channel_bookmarks b WHERE b.file_id=f.id)`

func (s *service) purgeFiles(ctx context.Context, stop, cutoff time.Time) (purged, error) {
	var total purged
	for time.Now().Before(stop) {
		var gone []doomedFile
		err := s.app.Tx(ctx, func(tx *core.Tx) error {
			if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock_shared($1)`, holdLock); err != nil {
				return err
			}
			type f struct{ id, msg core.ID }
			fs, err := collect(ctx, tx, func(v *f) []any { return []any{&v.id, &v.msg} },
				`SELECT f.id,f.message_id FROM files f WHERE `+expiredFile+` ORDER BY f.created_at LIMIT `+itoa(purgeBatch)+` FOR UPDATE OF f SKIP LOCKED`, cutoff)
			if err != nil || len(fs) == 0 {
				return err
			}
			ids, msgs := make([]core.ID, len(fs)), []core.ID{}
			for i, v := range fs {
				ids[i] = v.id
				if !v.msg.IsZero() {
					msgs = append(msgs, v.msg)
				}
			}
			if gone, err = retireFiles(ctx, tx, `f.id=ANY($1)`, ids); err != nil {
				return err
			}
			if err := emitUpdated(ctx, tx, msgs); err != nil {
				return err
			}
			// Everything else that is erased here leaves its row through the triggers on messages.
			_, err = tx.Exec(ctx, `SELECT message_changed(m.channel_id,m.id,'updated') FROM messages m WHERE m.id=ANY($1) AND m.deleted_at IS NULL`, msgs)
			return err
		})
		if err != nil {
			return total, err
		}
		s.removeBlobs(ctx, gone)
		total.files += int64(len(gone))
		if len(gone) < purgeBatch {
			break
		}
	}
	return total, nil
}

// retireFiles marks files deleted and detaches them, returning the ones whose bytes may now be removed. The files
// package retries any removal that fails, because the rows keep their storage key until it succeeds.
func retireFiles(ctx context.Context, tx *core.Tx, cond string, ids []core.ID) ([]doomedFile, error) {
	gone, err := collect(ctx, tx, (*doomedFile).dest, `SELECT f.id,f.storage_key FROM files f WHERE `+cond+` AND f.storage_key<>'' FOR UPDATE`, ids)
	if err != nil {
		return nil, err
	}
	all := make([]core.ID, len(gone))
	for i, f := range gone {
		all[i] = f.id
	}
	// Rows that share their bytes with a file that stays are dropped here and their blob left alone.
	shared, err := collect(ctx, tx, scalar[core.ID], `UPDATE files f SET storage_key='' WHERE f.id=ANY($1)
		AND EXISTS(SELECT 1 FROM files o WHERE o.storage_key=f.storage_key AND o.id<>ALL($1) AND o.deleted_at IS NULL) RETURNING f.id`, all)
	if err != nil {
		return nil, err
	}
	keep := gone[:0]
	for _, f := range gone {
		if !contains(shared, f.id) {
			keep = append(keep, f)
		}
	}
	_, err = tx.Exec(ctx, `UPDATE files f SET deleted_at=COALESCE(f.deleted_at,now()),message_id=NULL,name='removed',sha256='' WHERE f.id=ANY($1)`, all)
	return keep, err
}

func contains(ids []core.ID, id core.ID) bool {
	for _, v := range ids {
		if v == id {
			return true
		}
	}
	return false
}

// removeBlobs deletes stored bytes and reports how many could not be removed yet.
func (s *service) removeBlobs(ctx context.Context, files []doomedFile) (failed int) {
	for _, f := range files {
		if err := errors.Join(s.app.Blobs.Delete(ctx, f.key), s.app.Blobs.Delete(ctx, f.key+".thumb")); err != nil {
			s.app.Log.Warn("could not remove a stored file; cleanup will retry", "file", f.id, "err", err)
			failed++
			continue
		}
		if _, err := s.app.DB.Exec(ctx, `UPDATE files SET storage_key='' WHERE id=$1`, f.id); err != nil {
			s.app.Log.Warn("could not record a file removal", "file", f.id, "err", err)
		}
	}
	return failed
}

func recountThreads(ctx context.Context, tx *core.Tx, roots []core.ID) error {
	if len(roots) == 0 {
		return nil
	}
	_, err := tx.Exec(ctx, `UPDATE messages r SET reply_count=x.n, last_reply_at=x.at, last_reply_seq=x.seq FROM (
		SELECT t.root, count(m.id) AS n, max(m.created_at) AS at, max(m.seq) AS seq
		FROM (SELECT DISTINCT unnest($1::uuid[]) AS root) t LEFT JOIN messages m ON m.root_id=t.root AND m.deleted_at IS NULL AND m.kind<>'system' GROUP BY t.root) x
		WHERE r.id=x.root`, roots)
	return err
}

func (s *service) retentionPreview(c *core.Ctx) error {
	ctx := c.Context()
	set, err := load(ctx, s.app)
	if err != nil {
		return err
	}
	r := set.Retention
	fileCutoff := time.Time{} // nothing is older than the zero time
	if r.FileDays != nil {
		fileCutoff = ago(*r.FileDays)
	}
	var out struct {
		Messages int64 `json:"messages"`
		Files    int64 `json:"files"`
		Held     int64 `json:"held"`
	}
	// due: past its channel's policy or past the deleted-message grace period.
	const due = `WITH p AS (` + channelPolicies + `), due AS (
		SELECT m.id, m.root_id, m.deleted_at, msg_held(m.channel_id,m.user_id,m.created_at) AS held FROM messages m JOIN p ON p.id=m.channel_id
		WHERE (p.days IS NOT NULL AND m.created_at < now() - make_interval(days => p.days)) OR m.deleted_at < $2),
	 going AS (SELECT d.id FROM due d WHERE NOT d.held AND (d.root_id IS NOT NULL OR NOT EXISTS(
		SELECT 1 FROM messages x WHERE x.root_id=d.id AND NOT EXISTS(SELECT 1 FROM due y WHERE y.id=x.id AND NOT y.held)))) `
	err = s.app.DB.QueryRow(ctx, due+`SELECT (SELECT count(*) FROM going),
		(SELECT count(*) FROM files f WHERE f.deleted_at IS NULL AND (f.message_id IN (SELECT id FROM going)
		   OR (f.purpose='message' AND f.created_at<$3 AND NOT msg_held(f.channel_id,f.user_id,f.created_at)
		       AND NOT EXISTS(SELECT 1 FROM messages m WHERE m.id=f.message_id AND msg_held(m.channel_id,m.user_id,m.created_at))
		       AND NOT EXISTS(SELECT 1 FROM channel_bookmarks b WHERE b.file_id=f.id)))),
		(SELECT count(*) FROM due WHERE held)`, r.MessageDays, ago(r.PurgeDeletedDays), fileCutoff).Scan(&out.Messages, &out.Files, &out.Held)
	if err != nil {
		return err
	}
	return c.OK(out)
}
