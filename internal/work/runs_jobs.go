package work

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"unicode"
	"unicode/utf8"

	"muster/internal/core"

	"github.com/jackc/pgx/v5"
)

const runBotName = "muster-playbooks"

// bot is the account that sends reminders and suggestions. A message from the person being reminded would not
// count as a mention of them.
func (s *runs) bot(ctx context.Context) (*core.User, error) {
	if _, err := s.app.DB.Exec(ctx, `INSERT INTO users(id,username,email,display_name,kind,auth_source) VALUES($1,$2,$2||'@muster.invalid','Playbooks','bot','bot') ON CONFLICT DO NOTHING`, core.NewID(), runBotName); err != nil {
		return nil, err
	}
	u, err := core.ScanUser(s.app.DB.QueryRow(ctx, core.UserSelect+`WHERE u.username=$1 AND u.kind='bot' AND u.deactivated_at IS NULL`, runBotName))
	if core.IsNoRows(err) {
		return nil, fmt.Errorf("the %s bot account is missing or deactivated", runBotName)
	}
	return u, err
}

type reminder struct {
	RunID, ChannelID, TaskID, UserID core.ID
	Username, Title                  string
	Due                              int64
}

// claim marks due reminders as sent and returns them. The update and the row locks make each one go out once, however
// many pods run this at the same moment.
func (s *runs) claim(ctx context.Context, sql string, notify bool) ([]reminder, error) {
	var out []reminder
	err := s.app.Tx(ctx, func(tx *core.Tx) error {
		rows, err := tx.Query(ctx, sql)
		if err != nil {
			return err
		}
		if out, err = pgx.CollectRows(rows, pgx.RowToStructByPos[reminder]); err != nil || !notify {
			return err
		}
		ids := make([]core.ID, len(out))
		for i, r := range out {
			ids[i] = r.UserID
		}
		return catchUp(ctx, tx, ids...)
	})
	return out, err
}

// remind tells owners about overdue status updates and assignees about due tasks.
func (s *runs) remind(ctx context.Context) error {
	updates, err := s.claim(ctx, `UPDATE runs r SET update_reminded_at=now() FROM users u WHERE u.id=r.owner_id AND r.id IN (
		SELECT id FROM runs WHERE status='active' AND next_update_at<=now()
		AND (update_reminded_at IS NULL OR update_reminded_at<=now()-make_interval(mins=>COALESCE(update_every_minutes,1440)))
		ORDER BY next_update_at LIMIT 100 FOR UPDATE SKIP LOCKED)
		RETURNING r.id,r.channel_id,NULL::uuid,r.owner_id,u.username,r.name,extract(epoch FROM r.next_update_at)::bigint`, false)
	if err != nil {
		return err
	}
	tasks, err := s.claim(ctx, `UPDATE run_tasks t SET reminded_at=now() FROM runs r, users u WHERE r.id=t.run_id AND u.id=t.assignee_id AND t.id IN (
		SELECT x.id FROM run_tasks x JOIN runs y ON y.id=x.run_id WHERE y.status='active' AND x.state IN ('open','in_progress') AND x.reminded_at IS NULL
		AND x.assignee_id IS NOT NULL AND x.due_at<=now() ORDER BY x.due_at LIMIT 100 FOR UPDATE OF x SKIP LOCKED)
		RETURNING r.id,r.channel_id,t.id,t.assignee_id,u.username,t.title,extract(epoch FROM t.due_at)::bigint`, true)
	if err != nil {
		return err
	}
	if len(updates)+len(tasks) == 0 {
		return nil
	}
	bot, err := s.bot(ctx)
	if err != nil {
		return err
	}
	for _, r := range updates {
		s.post(ctx, bot, r.ChannelID, fmt.Sprintf("@%s a status update for **%s** is overdue.", r.Username, r.Title), map[string]any{"runId": r.RunID}, "")
	}
	for _, r := range tasks {
		s.post(ctx, bot, r.ChannelID, fmt.Sprintf("@%s the task “%s” is due.", r.Username, r.Title), map[string]any{"runId": r.RunID, "taskId": r.TaskID}, "")
	}
	return nil
}

// ───────── trigger phrases

// hasPhrase reports whether phrase appears in body as whole words, ignoring case.
func hasPhrase(body, phrase string) bool {
	body, phrase = strings.ToLower(body), strings.ToLower(phrase)
	word := func(r rune) bool { return unicode.IsLetter(r) || unicode.IsDigit(r) }
	for from := 0; phrase != ""; {
		i := strings.Index(body[from:], phrase)
		if i < 0 {
			return false
		}
		i += from
		before, _ := utf8.DecodeLastRuneInString(body[:i])
		after, _ := utf8.DecodeRuneInString(body[i+len(phrase):])
		if !(i > 0 && word(before)) && !(i+len(phrase) < len(body) && word(after)) {
			return true
		}
		_, n := utf8.DecodeRuneInString(body[i:])
		from = i + n
	}
	return false
}

// CheckTriggers suggests a playbook under a message that contains one of its trigger phrases. It costs one indexed
// query when the team has no playbook with triggers. A channel is offered the same playbook at most twice an hour.
func CheckTriggers(ctx context.Context, app *core.App, m *core.Message) error {
	if m == nil || m.Kind != "user" || m.Body == "" || m.BurnSeconds != nil || m.DeletedAt != nil {
		return nil
	}
	rows, err := app.DB.Query(ctx, `SELECT p.id,p.name,p.definition->'triggerPhrases' FROM playbooks p JOIN channels c ON c.team_id=p.team_id
		WHERE c.id=$1 AND c.archived_at IS NULL AND p.archived_at IS NULL AND jsonb_array_length(CASE WHEN jsonb_typeof(p.definition->'triggerPhrases')='array' THEN p.definition->'triggerPhrases' ELSE '[]' END)>0
		AND EXISTS(SELECT 1 FROM users u WHERE u.id=$2 AND u.kind='person' AND NOT u.is_guest)
		AND NOT EXISTS(SELECT 1 FROM runs r WHERE r.channel_id=c.id AND r.playbook_id=p.id AND r.status='active')
		AND NOT EXISTS(SELECT 1 FROM messages x WHERE x.channel_id=c.id AND x.kind='run' AND x.props->>'suggestPlaybookId'=p.id::text AND x.created_at>now()-interval '30 minutes')
		ORDER BY p.name`, m.ChannelID, m.UserID)
	if err != nil {
		return err
	}
	type candidate struct {
		ID      core.ID
		Name    string
		Phrases []string
	}
	found, err := pgx.CollectRows(rows, pgx.RowToStructByPos[candidate])
	if err != nil {
		return err
	}
	s := &runs{app}
	for _, p := range found {
		for _, phrase := range p.Phrases {
			if !hasPhrase(m.Body, phrase) {
				continue
			}
			bot, err := s.bot(ctx)
			if err != nil || app.Messages == nil {
				return err
			}
			root := m.RootID
			if root.IsZero() {
				root = m.ID
			}
			_, err = app.Messages.Post(ctx, bot, core.PostInput{ChannelID: m.ChannelID, RootID: root, Kind: "run", Broadcast: true, SkipAccess: true,
				Body:  "This looks like a job for the “" + p.Name + "” playbook.",
				Props: map[string]any{"suggestPlaybookId": p.ID}, ClientID: "suggest-" + p.ID.String() + "-" + m.ID.String()})
			return err // one suggestion per message
		}
	}
	return nil
}

// scanTriggers reads messages posted since the last pass. Sequence numbers are assigned in commit order, so a cursor
// never skips one. Messages older than ten minutes (after an outage or an import) are passed over.
func (s *runs) scanTriggers(ctx context.Context) error {
	var batch []*core.Message
	err := s.app.Tx(ctx, func(tx *core.Tx) error {
		// The first pass starts at the end of the log: history is not scanned.
		if _, err := tx.Exec(ctx, `INSERT INTO playbook_cursor(id,seq) SELECT 1,COALESCE(max(seq),0) FROM messages ON CONFLICT DO NOTHING`); err != nil {
			return err
		}
		var from, to int64
		err := tx.QueryRow(ctx, `SELECT seq FROM playbook_cursor WHERE id=1 FOR UPDATE SKIP LOCKED`).Scan(&from)
		if core.IsNoRows(err) {
			return nil // another pod is reading
		}
		if err != nil {
			return err
		}
		var wanted bool
		if err := tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM playbooks WHERE archived_at IS NULL AND definition->'triggerPhrases' NOT IN ('[]','null'))`).Scan(&wanted); err != nil {
			return err
		}
		if !wanted {
			_, err := tx.Exec(ctx, `UPDATE playbook_cursor SET seq=GREATEST(seq,(SELECT COALESCE(max(seq),0) FROM messages))`)
			return err
		}
		rows, err := tx.Query(ctx, `SELECT id,seq,channel_id,user_id,root_id,kind,body,burn_seconds,deleted_at,created_at<now()-interval '10 minutes' FROM messages WHERE seq>$1 ORDER BY seq LIMIT 200`, from)
		if err != nil {
			return err
		}
		defer rows.Close()
		for to = from; rows.Next(); {
			m := &core.Message{}
			var stale bool
			if err := rows.Scan(&m.ID, &m.Seq, &m.ChannelID, &m.UserID, &m.RootID, &m.Kind, &m.Body, &m.BurnSeconds, &m.DeletedAt, &stale); err != nil {
				return err
			}
			to = m.Seq
			if !stale {
				batch = append(batch, m)
			}
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return err
		}
		_, err = tx.Exec(ctx, `UPDATE playbook_cursor SET seq=$1`, to)
		return err
	})
	if err != nil {
		return err
	}
	var errs []error
	for _, m := range batch {
		errs = append(errs, CheckTriggers(ctx, s.app, m))
	}
	return errors.Join(errs...)
}
