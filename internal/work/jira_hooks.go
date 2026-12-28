package work

// News from Jira: the webhook, the poll that stands in for it, subscriptions, comments into linked threads, and
// replies from linked threads back to Jira. Webhook and poll name each change the same way, so it is posted once.
//
// A jira.updated event carries the issue to everyone in a channel. It is sent only to channels where the issue is
// already linked or subscribed, and only when the person who linked or subscribed can see the issue themselves.

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"math"
	"net/http"
	"slices"
	"strings"
	"time"

	"muster/internal/core"

	"github.com/jackc/pgx/v5"
)

type jiraChange struct {
	kind, id, who, text string // kind: created, transitioned, assigned or commented; id names this change for good
	at                  time.Time
	comment             *jiraRawComment
}

// once reports whether id is new, and remembers it.
func (s *jiraSvc) once(ctx context.Context, id string) (bool, error) {
	tag, err := s.app.DB.Exec(ctx, `INSERT INTO jira_seen(id) VALUES($1) ON CONFLICT DO NOTHING`, id)
	return tag.RowsAffected() == 1, err
}
func (s *jiraSvc) unsee(ctx context.Context, id string) {
	_, _ = s.app.DB.Exec(context.WithoutCancel(ctx), `DELETE FROM jira_seen WHERE id=$1`, id)
}

// announce sends jira.updated to the channels that hold this issue, once per version of it.
func (s *jiraSvc) announce(ctx context.Context, i JiraIssue) {
	id := "announce|" + i.Key + "|" + i.Updated.Format(time.RFC3339Nano)
	if fresh, err := s.once(ctx, id); err != nil || !fresh {
		return
	}
	rows, err := s.app.DB.Query(ctx, `SELECT l.channel_id,m.user_id FROM jira_links l JOIN messages m ON m.id=l.message_id AND m.deleted_at IS NULL WHERE l.issue_key=$1
		UNION SELECT j.channel_id,j.creator_id FROM jira_sub_posts p JOIN jira_subscriptions j ON j.id=p.subscription_id WHERE p.issue_key=$1`, i.Key)
	if err != nil {
		s.app.Log.Warn("jira: announce", "err", err)
		return
	}
	type pair struct{ Channel, User core.ID }
	pairs, err := pgx.CollectRows(rows, pgx.RowToStructByPos[pair])
	if err != nil {
		return
	}
	i.Stale = false
	done, sees := map[core.ID]bool{}, map[core.ID]bool{}
	for _, p := range pairs {
		if done[p.Channel] {
			continue
		}
		ok, known := sees[p.User]
		if !known {
			ok = s.canSee(ctx, p.User, i.Key)
			sees[p.User] = ok
		}
		if ok {
			done[p.Channel] = true
			if err := s.app.Emit(ctx, core.ToChannel(p.Channel), "jira.updated", map[string]any{"issue": i}); err != nil {
				s.app.Log.Warn("jira: announce", "err", err)
			}
		}
	}
}

// ingest takes in one issue as Jira just reported it, with what changed.
func (s *jiraSvc) ingest(ctx context.Context, raw *jiraRaw, changes []jiraChange) error {
	link := ""
	if sv := s.service(); sv != nil {
		link, _ = s.epicFields(ctx, sv)
	} else {
		s.mu.Lock()
		link = s.epicField
		s.mu.Unlock()
	}
	issue := raw.issue(s.c.base, link)
	var old []byte
	err := s.app.DB.QueryRow(ctx, `SELECT data FROM jira_issues WHERE key=$1`, issue.Key).Scan(&old)
	if err != nil && !core.IsNoRows(err) {
		return err
	}
	var prev JiraIssue
	if old != nil {
		if err := json.Unmarshal(old, &prev); err != nil {
			return err
		}
	}
	if raw.complete() {
		if issue.EpicKey == "" && link == "" && !s.c.cloud {
			issue.EpicKey, issue.EpicName = prev.EpicKey, prev.EpicName
		}
		if _, err := s.store(ctx, issue); err != nil {
			return err
		}
		if prev.Updated.After(issue.Updated) {
			issue = prev // an older delivery arrived late
		}
		s.announce(ctx, issue)
	} else if old != nil {
		issue = prev
	}
	for _, ch := range changes {
		if ch.comment != nil && len(ch.comment.Visibility) > 0 && string(ch.comment.Visibility) != "null" {
			continue // a comment restricted to a role or group stays in Jira
		}
		if err := s.toSubscriptions(ctx, issue, ch); err != nil {
			return err
		}
		if ch.comment != nil {
			if err := s.toThreads(ctx, issue, ch); err != nil {
				return err
			}
		}
	}
	return nil
}

// bot is the account that subscription and comment posts come from.
func (s *jiraSvc) bot(ctx context.Context) (*core.User, error) {
	for _, name := range []string{"jira", "jira-bot", "muster-jira"} {
		_, err := s.app.DB.Exec(ctx, `INSERT INTO users(id,username,email,display_name,kind,auth_source) VALUES($1,$2,$2||'@bots.invalid','Jira','bot','bot') ON CONFLICT DO NOTHING`, core.NewID(), name)
		if err != nil {
			return nil, err
		}
		u, err := core.ScanUser(s.app.DB.QueryRow(ctx, core.UserSelect+`WHERE u.username=$1 AND u.kind='bot' AND u.owner_id IS NULL`, name))
		if !core.IsNoRows(err) {
			return u, err
		}
	}
	return nil, errors.New("jira: the bot usernames are all taken by other accounts")
}

type jiraFilter struct {
	Types      []string `json:"types,omitempty"`
	Labels     []string `json:"labels,omitempty"`
	Priorities []string `json:"priorities,omitempty"`
	Statuses   []string `json:"statuses,omitempty"`
}

func (f jiraFilter) match(i JiraIssue) bool {
	one := func(want []string, have ...string) bool {
		return len(want) == 0 || slices.ContainsFunc(want, func(w string) bool {
			return slices.ContainsFunc(have, func(h string) bool { return strings.EqualFold(w, h) })
		})
	}
	return one(f.Types, i.Type) && one(f.Labels, i.Labels...) && one(f.Priorities, i.Priority) && one(f.Statuses, i.Status)
}

type jiraSubscription struct {
	ID        core.ID    `json:"id"`
	ChannelID core.ID    `json:"channelId"`
	Name      string     `json:"name"`
	Project   string     `json:"project"`
	Filter    jiraFilter `json:"filter"`
	Events    []string   `json:"events"`
}

// late is how far before a subscription or link a change may be stamped, allowing for clocks that disagree.
const jiraLate = 2 * time.Minute

func (s *jiraSvc) toSubscriptions(ctx context.Context, i JiraIssue, ch jiraChange) error {
	rows, err := s.app.DB.Query(ctx, `SELECT j.id,j.channel_id,j.name,j.project,j.filter,j.events,COALESCE(j.creator_id,'00000000-0000-0000-0000-000000000000'),j.created_at
		FROM jira_subscriptions j JOIN channels c ON c.id=j.channel_id AND c.archived_at IS NULL WHERE j.project=$1`, i.Project)
	if err != nil {
		return err
	}
	type sub struct {
		jiraSubscription
		creator core.ID
		since   time.Time
	}
	subs, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (x sub, err error) {
		err = r.Scan(&x.ID, &x.ChannelID, &x.Name, &x.Project, &x.Filter, &x.Events, &x.creator, &x.since)
		return
	})
	if err != nil {
		return err
	}
	for _, x := range subs {
		if !slices.Contains(x.Events, ch.kind) || !x.Filter.match(i) || ch.at.Before(x.since.Add(-jiraLate)) || !s.canSee(ctx, x.creator, i.Key) {
			continue
		}
		// The channel a comment was copied from already shows the words.
		if ch.comment != nil {
			if from, ok := s.copiedFrom(ch.comment.Body); ok {
				var same bool
				if err := s.app.DB.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM messages WHERE id=$1 AND channel_id=$2)`, from, x.ChannelID).Scan(&same); err != nil {
					return err
				}
				if same {
					continue
				}
			}
		}
		seen := "sub|" + x.ID.String() + "|" + ch.id
		fresh, err := s.once(ctx, seen)
		if err != nil {
			return err
		}
		if fresh {
			if err := s.post(ctx, x.ID, x.ChannelID, i, ch.text); err != nil {
				s.unsee(ctx, seen)
				return err
			}
		}
	}
	return nil
}

func (s *jiraSvc) copiedFrom(body string) (core.ID, bool) {
	_, rest, ok := strings.Cut(body, s.marker())
	if !ok || len(rest) < 36 {
		return core.ID{}, false
	}
	id, err := core.ParseID(rest[:36])
	return id, err == nil
}

var jiraColors = map[string]string{"todo": "#6b778c", "in_progress": "#0052cc", "done": "#36b37e"}

// post writes a subscription message, or adds to the one this issue got in the last minute.
func (s *jiraSvc) post(ctx context.Context, sub, channel core.ID, i JiraIssue, line string) error {
	bot, err := s.bot(ctx)
	if err != nil {
		return err
	}
	// The transaction below holds one connection while posting takes another.
	s.posting.Lock()
	defer s.posting.Unlock()
	return s.app.Tx(ctx, func(tx *core.Tx) error {
		if _, err := tx.Exec(ctx, `INSERT INTO jira_sub_posts(subscription_id,issue_key) VALUES($1,$2) ON CONFLICT DO NOTHING`, sub, i.Key); err != nil {
			return err
		}
		// The row lock makes concurrent deliveries for one issue take turns.
		var msg core.ID
		var lines []string
		var recent bool
		if err := tx.QueryRow(ctx, `SELECT p.message_id,p.lines,p.posted_at>now()-interval '60 seconds' FROM jira_sub_posts p WHERE subscription_id=$1 AND issue_key=$2 FOR UPDATE`, sub, i.Key).Scan(&msg, &lines, &recent); err != nil {
			return err
		}
		if recent && !msg.IsZero() {
			if err := tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM messages WHERE id=$1 AND deleted_at IS NULL)`, msg).Scan(&recent); err != nil {
				return err
			}
		}
		if !recent || msg.IsZero() {
			lines, msg = nil, core.ID{}
		}
		lines = append(lines, line)
		assignee := i.AssigneeDisplay
		if assignee == "" {
			assignee = "Unassigned"
		}
		field := func(t, v string) map[string]any { return map[string]any{"title": t, "value": v, "short": true} }
		att := []any{map[string]any{"fallback": i.Key + ": " + i.Summary, "color": jiraColors[i.StatusCategory], "title": i.Key + " " + i.Summary, "title_link": i.URL,
			"text": strings.Join(lines, "\n"), "fields": []any{field("Status", i.Status), field("Assignee", assignee), field("Type", i.Type), field("Priority", i.Priority)}, "footer": "Jira"}}
		if msg.IsZero() {
			m, err := s.app.Messages.Post(ctx, bot, core.PostInput{ChannelID: channel, Kind: "jira", Props: map[string]any{"attachments": att}, Silent: true, SkipAccess: true})
			if err != nil {
				return err
			}
			msg = m.ID
			_, err = tx.Exec(ctx, `UPDATE jira_sub_posts SET message_id=$3,lines=$4,posted_at=now() WHERE subscription_id=$1 AND issue_key=$2`, sub, i.Key, msg, lines)
			return err
		}
		if err := s.app.Messages.UpdateProps(ctx, msg, map[string]any{"attachments": att}); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, `UPDATE jira_sub_posts SET lines=$3 WHERE subscription_id=$1 AND issue_key=$2`, sub, i.Key, lines)
		return err
	})
}

// toThreads copies a new Jira comment into the threads linked to the issue.
func (s *jiraSvc) toThreads(ctx context.Context, i JiraIssue, ch jiraChange) error {
	if _, ok := s.copiedFrom(ch.comment.Body); ok {
		return nil // it came from Muster
	}
	rows, err := s.app.DB.Query(ctx, `SELECT l.message_id,l.channel_id,m.user_id,l.created_at FROM jira_links l JOIN messages m ON m.id=l.message_id AND m.deleted_at IS NULL
		JOIN channels c ON c.id=l.channel_id AND c.archived_at IS NULL WHERE l.issue_key=$1 AND l.sync_comments`, i.Key)
	if err != nil {
		return err
	}
	type link struct {
		Root, Channel, User core.ID
		Since               time.Time
	}
	links, err := pgx.CollectRows(rows, pgx.RowToStructByPos[link])
	if err != nil || len(links) == 0 {
		return err
	}
	bot, err := s.bot(ctx)
	if err != nil {
		return err
	}
	for _, l := range links {
		if ch.at.Before(l.Since.Add(-jiraLate)) || !s.canSee(ctx, l.User, i.Key) {
			continue
		}
		seen := "thread|" + l.Root.String() + "|" + ch.id
		fresh, err := s.once(ctx, seen)
		if err != nil {
			return err
		}
		if !fresh {
			continue
		}
		body := "**" + ch.who + "** commented in Jira:\n> " + strings.ReplaceAll(core.Truncate(ch.comment.Body, 4000), "\n", "\n> ")
		if _, err := s.app.Messages.Post(ctx, bot, core.PostInput{ChannelID: l.Channel, RootID: l.Root, Kind: "jira", Body: body, Silent: true, SkipAccess: true}); err != nil {
			s.unsee(ctx, seen)
			return err
		}
	}
	return nil
}

// ───────── changes, from the webhook or from a polled changelog

func jiraHistoryChanges(key string, h jiraHistory) (out []jiraChange) {
	who := h.Author.display()
	if who == "" {
		who = "Someone"
	}
	for _, it := range h.Items {
		switch it.Field {
		case "status":
			out = append(out, jiraChange{kind: "transitioned", id: "status:" + key + ":" + h.ID, who: who, at: h.Created.Time,
				text: who + " moved it from " + it.FromString + " to " + it.ToString})
		case "assignee":
			text := who + " removed the assignee"
			if it.ToString != "" {
				text = who + " assigned it to " + it.ToString
			}
			out = append(out, jiraChange{kind: "assigned", id: "assignee:" + key + ":" + h.ID, who: who, at: h.Created.Time, text: text})
		}
	}
	return out
}

func jiraCommentChange(c jiraRawComment) jiraChange {
	who := c.Author.display()
	if who == "" {
		who = "Someone"
	}
	return jiraChange{kind: "commented", id: "comment:" + c.ID, who: who, at: c.Created.Time, comment: &c,
		text: who + " commented: " + core.Truncate(strings.Join(strings.Fields(c.Body), " "), 280)}
}

func jiraCreatedChange(key, who, summary string, at time.Time) jiraChange {
	if who == "" {
		who = "someone"
	}
	return jiraChange{kind: "created", id: "created:" + key, who: who, at: at, text: "Created by " + who + ": " + summary}
}

func (s *jiraSvc) webhook(c *core.Ctx) error {
	secret := s.app.Cfg.Jira.WebhookSecret
	if s.c.base == "" || secret == "" {
		return core.NotFound("That webhook")
	}
	given, want := sha256.Sum256([]byte(c.Query("secret"))), sha256.Sum256([]byte(secret))
	refuse := func() error {
		s.app.Log.Warn("jira webhook refused: wrong secret", "ip", c.IP())
		return &core.Error{Status: 401, Code: "unauthenticated", Msg: "The webhook secret is wrong."}
	}
	if !hmac.Equal(given[:], want[:]) && c.R.Header.Get("X-Hub-Signature") == "" {
		return refuse() // before reading megabytes from a stranger
	}
	body, err := io.ReadAll(http.MaxBytesReader(c.W, c.R.Body, 5<<20))
	if err != nil {
		return core.BadRequest("The webhook body is too large.")
	}
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write(body)
	sig, _ := hex.DecodeString(strings.TrimPrefix(c.R.Header.Get("X-Hub-Signature"), "sha256="))
	if !hmac.Equal(given[:], want[:]) && !hmac.Equal(sig, mac.Sum(nil)) {
		return refuse()
	}
	var p struct {
		Timestamp int64     `json:"timestamp"`
		Event     string    `json:"webhookEvent"`
		EventType string    `json:"issue_event_type_name"`
		User      *jiraUser `json:"user"`
		Issue     jiraRaw   `json:"issue"`
		Changelog struct {
			ID    string `json:"id"`
			Items []struct {
				Field      string `json:"field"`
				FromString string `json:"fromString"`
				ToString   string `json:"toString"`
			} `json:"items"`
		} `json:"changelog"`
		Comment *jiraRawComment `json:"comment"`
	}
	if err := json.Unmarshal(body, &p); err != nil {
		return core.BadRequest("The webhook body is not JSON.")
	}
	at := time.Now()
	if p.Timestamp > 0 {
		at = time.UnixMilli(p.Timestamp)
	}
	if !jiraKeyRe.MatchString(p.Issue.Key) || time.Since(at) > 24*time.Hour {
		return c.NoContent() // nothing about an issue, or a replay of an old delivery
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(c.Context()), 30*time.Second)
	defer cancel()
	key := p.Issue.Key
	if p.Event == "jira:issue_deleted" {
		for _, q := range []string{`DELETE FROM jira_issues WHERE key=$1`, `DELETE FROM jira_access WHERE issue_key=$1`} {
			if _, err := s.app.DB.Exec(ctx, q, key); err != nil {
				return err
			}
		}
		return c.NoContent()
	}
	var changes []jiraChange
	if p.Event == "jira:issue_created" {
		var summary string
		p.Issue.get("summary", &summary)
		changes = append(changes, jiraCreatedChange(key, p.User.display(), summary, at))
	}
	if p.Event == "jira:issue_updated" && p.Changelog.ID != "" {
		changes = append(changes, jiraHistoryChanges(key, jiraHistory{ID: p.Changelog.ID, Author: p.User, Created: jiraTime{at}, Items: p.Changelog.Items})...)
	}
	// An edit of an old comment also carries it; only new comments are news.
	if p.Comment != nil && p.Comment.ID != "" && (p.Event == "comment_created" || p.EventType == "issue_commented") {
		changes = append(changes, jiraCommentChange(*p.Comment))
	}
	if err := s.ingest(ctx, &p.Issue, changes); err != nil {
		return err
	}
	return c.NoContent()
}

// poll asks what changed, for installs where Jira cannot reach Muster. It needs the service token.
func (s *jiraSvc) poll(ctx context.Context) error {
	a := s.service()
	if a == nil {
		return nil
	}
	start := time.Now()
	var last time.Time
	err := s.app.DB.QueryRow(ctx, `SELECT at FROM jira_state WHERE name='poll'`).Scan(&last)
	if core.IsNoRows(err) {
		last = start.Add(-5 * time.Minute)
	} else if err != nil {
		return err
	}
	minutes := min(max(int(math.Ceil(start.Sub(last).Minutes()))+2, 3), 1440)
	since := start.Add(-time.Duration(minutes) * time.Minute)
	rows, err := s.app.DB.Query(ctx, `SELECT DISTINCT project FROM jira_subscriptions`)
	if err != nil {
		return err
	}
	projects, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return err
	}
	rows, err = s.app.DB.Query(ctx, `SELECT DISTINCT l.issue_key FROM jira_links l JOIN jira_issues i ON i.key=l.issue_key WHERE NOT i.project=ANY($1) LIMIT 2000`, projects)
	if err != nil {
		return err
	}
	keys, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return err
	}
	var queries []string
	window := " AND updated >= -" + itoa(minutes) + "m ORDER BY updated ASC"
	if len(projects) > 0 {
		queries = append(queries, `project in ("`+strings.Join(projects, `","`)+`")`+window)
	}
	for chunk := range slices.Chunk(keys, 100) {
		queries = append(queries, "key in ("+strings.Join(chunk, ",")+")"+window)
	}
	for _, q := range queries {
		raws, err := s.search(ctx, a, q, 1000, s.wanted(ctx, a, "comment", "created"), true)
		if errors.Is(err, errJiraDown) {
			return nil // try again next time, from the same point
		}
		if err != nil {
			return err
		}
		found := make([]string, len(raws))
		for n := range raws {
			r := &raws[n]
			found[n] = r.Key
			var changes []jiraChange
			var created jiraTime
			var reporter *jiraUser
			var summary string
			r.get("created", &created)
			r.get("reporter", &reporter)
			r.get("summary", &summary)
			if created.After(since) {
				changes = append(changes, jiraCreatedChange(r.Key, reporter.display(), summary, created.Time))
			}
			for _, h := range r.Changelog.Histories {
				if h.Created.After(since) {
					changes = append(changes, jiraHistoryChanges(r.Key, h)...)
				}
			}
			var com struct {
				Comments []jiraRawComment `json:"comments"`
			}
			r.get("comment", &com)
			for _, cm := range com.Comments {
				if cm.Created.After(since) {
					changes = append(changes, jiraCommentChange(cm))
				}
			}
			slices.SortStableFunc(changes, func(a, b jiraChange) int { return a.at.Compare(b.at) })
			if err := s.ingest(ctx, r, changes); err != nil {
				return err
			}
		}
		if err := s.grant(ctx, a.viewer, found); err != nil {
			return err
		}
	}
	_, err = s.app.DB.Exec(ctx, `INSERT INTO jira_state(name,at) VALUES('poll',$1) ON CONFLICT(name) DO UPDATE SET at=$1`, start)
	return err
}

// syncComments copies new replies of linked threads to Jira, each once, as the person who wrote it.
func (s *jiraSvc) syncComments(ctx context.Context) error {
	if _, err := s.app.DB.Exec(ctx, `INSERT INTO jira_comment_sync(issue_key,message_id) SELECT l.issue_key,m.id FROM jira_links l
		JOIN messages m ON m.root_id=l.message_id AND m.created_at>=l.created_at AND m.deleted_at IS NULL AND m.burn_seconds IS NULL AND m.kind IN ('user','bot')
		WHERE l.sync_comments AND m.created_at>now()-interval '3 days' ON CONFLICT DO NOTHING`); err != nil {
		return err
	}
	for range 30 {
		var key string
		var id core.ID
		var attempts int
		// Claimed for a minute. Replies for one issue go in order.
		err := s.app.DB.QueryRow(ctx, `UPDATE jira_comment_sync t SET attempts=attempts+1,next_at=now()+interval '1 minute'
			WHERE (t.issue_key,t.message_id)=(SELECT q.issue_key,q.message_id FROM jira_comment_sync q WHERE q.done_at IS NULL AND q.next_at<=now()
			 AND NOT EXISTS(SELECT 1 FROM jira_comment_sync e WHERE e.issue_key=q.issue_key AND e.done_at IS NULL AND e.message_id<q.message_id AND e.next_at>now())
			 ORDER BY q.message_id LIMIT 1 FOR UPDATE SKIP LOCKED) RETURNING t.issue_key,t.message_id,t.attempts`).Scan(&key, &id, &attempts)
		if core.IsNoRows(err) {
			return nil
		}
		if err != nil {
			return err
		}
		reason, retry, err := s.copyReply(ctx, key, id, attempts)
		if err != nil {
			return err
		}
		if !retry {
			if _, err := s.app.DB.Exec(ctx, `UPDATE jira_comment_sync SET done_at=now(),error=$3 WHERE issue_key=$1 AND message_id=$2`, key, id, reason); err != nil {
				return err
			}
		}
	}
	return nil
}

// copyReply posts one reply. retry leaves it queued; reason says why it was given up on.
func (s *jiraSvc) copyReply(ctx context.Context, key string, id core.ID, attempts int) (reason string, retry bool, err error) {
	var body, name string
	var author, root, channel core.ID
	var files int
	var old bool
	err = s.app.DB.QueryRow(ctx, `SELECT m.body,u.username,m.user_id,m.root_id,m.channel_id,(SELECT count(*) FROM files f WHERE f.message_id=m.id),m.created_at<now()-interval '3 days'
		FROM messages m JOIN users u ON u.id=m.user_id JOIN channels c ON c.id=m.channel_id AND c.archived_at IS NULL
		WHERE m.id=$1 AND m.deleted_at IS NULL AND EXISTS(SELECT 1 FROM jira_links l WHERE l.issue_key=$2 AND l.message_id=m.root_id AND l.sync_comments)`, id, key).
		Scan(&body, &name, &author, &root, &channel, &files, &old)
	if core.IsNoRows(err) {
		return "the reply or its link is gone", false, nil
	}
	if err != nil {
		return "", false, err
	}
	if old {
		return "gave up after three days", false, nil
	}
	if files > 0 {
		body += "\n(" + itoa(files) + " file(s) attached in Muster)"
	}
	marker := s.marker() + id.String()
	// notice tells the thread once, per person, why replies are not reaching Jira.
	notice := func(why, text string) (string, bool, error) {
		seen := "notice|" + root.String() + "|" + author.String() + "|" + why
		if fresh, err := s.once(ctx, seen); err != nil || !fresh {
			return why, false, err
		}
		bot, err := s.bot(ctx)
		if err == nil {
			_, err = s.app.Messages.Post(ctx, bot, core.PostInput{ChannelID: channel, RootID: root, Kind: "jira", Body: text, Silent: true, SkipAccess: true})
		}
		if err != nil {
			s.unsee(ctx, seen)
		}
		return why, false, err
	}
	a, err := s.own(ctx, author)
	if errors.Is(err, errJiraNotLinked) {
		return notice("not linked", "Replies from @"+name+" are not copied to "+key+" because no Jira account is linked. Link one under settings.")
	}
	if err != nil {
		return "", false, err
	}
	if attempts > 1 { // an earlier try may have reached Jira without us hearing back
		var res struct {
			Comments []jiraRawComment `json:"comments"`
		}
		err = s.do(ctx, a, "GET", "/issue/"+key+"/comment?orderBy=-created&maxResults=100", nil, &res)
		if err == nil && slices.ContainsFunc(res.Comments, func(c jiraRawComment) bool { return strings.Contains(c.Body, marker) }) {
			return "", false, nil
		}
	}
	if err == nil {
		err = s.addComment(ctx, a, key, body+"\n\n"+marker)
	}
	switch {
	case err == nil:
		s.app.Audit(nil, "jira.issue.comment", "jira_issue", key, map[string]any{"key": key, "userId": author.String(), "messageId": id.String(), "via": "thread"}, "success")
		return "", false, nil
	case errors.Is(err, errJiraUnlinked):
		return notice("token refused", "Jira no longer accepts the token of @"+name+", so the reply was not copied to "+key+". Link the account again under settings.")
	case errors.Is(err, errJiraDown):
		return "", true, nil
	case jiraStatusOf(err) != 0:
		s.app.Audit(nil, "jira.issue.comment", "jira_issue", key, map[string]any{"key": key, "userId": author.String(), "via": "thread"}, "failure")
		return notice("refused", "Jira did not let @"+name+" comment on "+key+", so the reply was not copied.")
	}
	return "", false, err
}

func (s *jiraSvc) prune(ctx context.Context) error {
	for _, q := range []string{`DELETE FROM jira_seen WHERE at<now()-interval '7 days'`, `DELETE FROM jira_access WHERE checked_at<now()-interval '30 days'`} {
		if _, err := s.app.DB.Exec(ctx, q); err != nil {
			return err
		}
	}
	return nil
}

// ───────── subscriptions

func (s *jiraSvc) subscriptions(c *core.Ctx) error {
	ch, err := c.ParamID("id")
	if err != nil {
		return err
	}
	if _, err := s.app.CanRead(c.Context(), c.User, ch); err != nil {
		return err
	}
	rows, err := s.app.DB.Query(c.Context(), `SELECT id,channel_id,name,project,filter,events FROM jira_subscriptions WHERE channel_id=$1 ORDER BY created_at`, ch)
	if err != nil {
		return err
	}
	out, err := pgx.CollectRows(rows, pgx.RowToStructByPos[jiraSubscription])
	if err != nil {
		return err
	}
	return jiraItems(c, append([]jiraSubscription{}, out...))
}

var jiraEvents = []string{"created", "transitioned", "commented", "assigned"}

func (s *jiraSvc) subscribe(c *core.Ctx) error {
	ch, err := c.ParamID("id")
	if err != nil {
		return err
	}
	ctx := c.Context()
	if _, err := s.app.CanPost(ctx, c.User, ch); err != nil {
		return err
	}
	var in jiraSubscription
	if err := c.Bind(&in); err != nil {
		return err
	}
	if in.Project, err = jiraProject(in.Project); err != nil {
		return err
	}
	if len(in.Events) == 0 {
		in.Events = jiraEvents
	}
	for _, e := range in.Events {
		if !slices.Contains(jiraEvents, e) {
			return core.Invalid("events", "Choose from created, transitioned, commented and assigned.")
		}
	}
	if in.Name = strings.TrimSpace(in.Name); in.Name == "" {
		in.Name = in.Project + " updates"
	}
	in.Name = core.Truncate(in.Name, 100)
	a, err := s.own(ctx, c.User.ID)
	if err != nil {
		return err
	}
	if err := s.do(ctx, a, "GET", "/project/"+in.Project, nil, nil); err != nil {
		if st := jiraStatusOf(err); st == 403 || st == 404 {
			s.app.Audit(c, "jira.subscription.create", "channel", ch.String(), map[string]any{"project": in.Project}, "denied")
			return core.Invalid("project", "Your Jira account cannot see project "+in.Project+".")
		}
		return jiraHuman(err)
	}
	in.ID, in.ChannelID = core.NewID(), ch
	if _, err := s.app.DB.Exec(ctx, `INSERT INTO jira_subscriptions(id,channel_id,name,project,filter,events,creator_id) VALUES($1,$2,$3,$4,$5,$6,$7)`,
		in.ID, ch, in.Name, in.Project, in.Filter, in.Events, c.User.ID); err != nil {
		return err
	}
	s.app.Audit(c, "jira.subscription.create", "channel", ch.String(), map[string]any{"project": in.Project, "subscriptionId": in.ID.String()}, "success")
	return c.JSON(201, in)
}

func (s *jiraSvc) unsubscribe(c *core.Ctx) error {
	id, err := c.ParamID("id")
	if err != nil {
		return err
	}
	ctx := c.Context()
	var ch, creator core.ID
	var project string
	err = s.app.DB.QueryRow(ctx, `SELECT channel_id,creator_id,project FROM jira_subscriptions WHERE id=$1`, id).Scan(&ch, &creator, &project)
	if core.IsNoRows(err) {
		return core.NotFound("That subscription")
	}
	if err != nil {
		return err
	}
	x, err := s.app.CanRead(ctx, c.User, ch)
	if err != nil {
		return core.NotFound("That subscription")
	}
	if !x.CanManage && !(creator == c.User.ID && x.Member) {
		return core.Forbidden("Only the person who added this subscription or a channel admin can remove it.")
	}
	if _, err := s.app.DB.Exec(ctx, `DELETE FROM jira_subscriptions WHERE id=$1`, id); err != nil {
		return err
	}
	s.app.Audit(c, "jira.subscription.delete", "channel", ch.String(), map[string]any{"project": project, "subscriptionId": id.String()}, "success")
	return c.NoContent()
}
