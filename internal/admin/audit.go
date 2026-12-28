package admin

import (
	"encoding/csv"
	"encoding/json"
	"net/http"
	"strconv"
	"strings"
	"time"

	"muster/internal/core"
)

type auditEntry struct {
	ID         int64          `json:"id"`
	At         time.Time      `json:"at"`
	ActorID    core.ID        `json:"actorId"`
	ActorName  string         `json:"actorName"`
	Action     string         `json:"action"`
	TargetType string         `json:"targetType"`
	TargetID   string         `json:"targetId"`
	Outcome    string         `json:"outcome"`
	IP         string         `json:"ip"`
	Detail     map[string]any `json:"detail"`
}

func (e *auditEntry) dest() []any {
	return []any{&e.ID, &e.At, &e.ActorID, &e.ActorName, &e.Action, &e.TargetType, &e.TargetID, &e.Outcome, &e.IP, &e.Detail}
}

const auditCols = `id,at,actor_id,actor_name,action,target_type,target_id,outcome,ip,detail`

// parseWhen reads an RFC 3339 time or a date. A date used as an end includes that whole day.
func parseWhen(v string, end bool) (*time.Time, error) {
	if v == "" {
		return nil, nil
	}
	if t, err := time.Parse(time.RFC3339, v); err == nil {
		return &t, nil
	}
	t, err := time.Parse(time.DateOnly, v)
	if err != nil {
		return nil, core.BadRequest("%q is not a date. Write it like 2026-01-31.", v)
	}
	if end {
		t = t.Add(24*time.Hour - time.Microsecond)
	}
	return &t, nil
}

// auditFilter builds the WHERE clause shared by search and export.
func auditFilter(c *core.Ctx) (string, []any, map[string]any, error) {
	where := []string{"true"}
	var args []any
	used := map[string]any{}
	add := func(name, value, cond string, arg any) {
		args = append(args, arg)
		where = append(where, strings.ReplaceAll(cond, "?", "$"+strconv.Itoa(len(args))))
		used[name] = value
	}
	if v := c.Query("q"); v != "" {
		add("q", v, `(action ILIKE ? OR actor_name ILIKE ? OR target_type ILIKE ? OR target_id ILIKE ? OR ip ILIKE ? OR detail::text ILIKE ?)`, likeArg(v))
	}
	if v := c.Query("actor"); v != "" {
		if id, err := core.ParseID(v); err == nil {
			add("actor", v, `actor_id=?`, id)
		} else {
			add("actor", v, `actor_name=?`, strings.TrimPrefix(v, "@"))
		}
	}
	if v := c.Query("action"); v != "" {
		// "user." matches every user action; anything else matches exactly.
		if strings.HasSuffix(v, ".") {
			add("action", v, `starts_with(action,?)`, v)
		} else {
			add("action", v, `action=?`, v)
		}
	}
	if v := c.Query("outcome"); v != "" {
		add("outcome", v, `outcome=?`, v)
	}
	for _, p := range []struct {
		name, cond string
		end        bool
	}{{"from", `at>=?`, false}, {"to", `at<=?`, true}} {
		t, err := parseWhen(c.Query(p.name), p.end)
		if err != nil {
			return "", nil, nil, err
		}
		if t != nil {
			add(p.name, c.Query(p.name), p.cond, *t)
		}
	}
	return strings.Join(where, " AND "), args, used, nil
}

func (s *service) searchAudit(c *core.Ctx) error {
	where, args, used, err := auditFilter(c)
	if err != nil {
		return err
	}
	if v := c.Query("cursor"); v != "" {
		n, err := strconv.ParseInt(v, 10, 64)
		if err != nil {
			return core.BadRequest("That cursor is not valid. Run the search again.")
		}
		args = append(args, n)
		where += " AND id < $" + strconv.Itoa(len(args))
	}
	limit := limitOf(c)
	entries, err := collect(c.Context(), s.app.DB, (*auditEntry).dest, `SELECT `+auditCols+` FROM audit_log WHERE `+where+` ORDER BY id DESC LIMIT `+itoa(int64(limit+1)), args...)
	if err != nil {
		return err
	}
	// Reading the log is itself recorded, after the query so a search does not return its own entry.
	s.app.Audit(c, "audit.read", "audit_log", "", map[string]any{"filter": used, "cursor": c.Query("cursor")}, "")
	return c.OK(page(entries, limit, func(e auditEntry) string { return itoa(e.ID) }))
}

func (s *service) exportAudit(c *core.Ctx) error {
	format := c.Query("format")
	if format == "" {
		format = "csv"
	}
	if format != "csv" && format != "jsonl" {
		return core.BadRequest("format is csv or jsonl.")
	}
	where, args, used, err := auditFilter(c)
	if err != nil {
		return err
	}
	s.app.Audit(c, "audit.exported", "audit_log", "", map[string]any{"filter": used, "format": format}, "")
	rows, err := s.app.DB.Query(c.Context(), `SELECT `+auditCols+` FROM audit_log WHERE `+where+` ORDER BY id`, args...)
	if err != nil {
		return err
	}
	defer rows.Close()
	h := c.W.Header()
	h.Set("Content-Type", map[string]string{"csv": "text/csv; charset=utf-8", "jsonl": "application/x-ndjson"}[format])
	h.Set("Content-Disposition", `attachment; filename="audit-`+time.Now().UTC().Format("20060102-150405")+"."+format+`"`)
	h.Set("Cache-Control", "no-store")
	c.W.WriteHeader(200)
	cw, je := csv.NewWriter(c.W), json.NewEncoder(c.W)
	if format == "csv" {
		cw.Write([]string{"id", "at", "actorId", "actorName", "action", "targetType", "targetId", "outcome", "ip", "detail"})
	}
	for rows.Next() {
		var e auditEntry
		if err := rows.Scan(e.dest()...); err != nil {
			s.abort("audit export", err) // the status is already sent; cut the connection so the file is not mistaken for complete
		}
		if format == "jsonl" {
			err = je.Encode(e)
		} else {
			detail, _ := json.Marshal(e.Detail)
			actor := ""
			if !e.ActorID.IsZero() {
				actor = e.ActorID.String()
			}
			rec := []string{itoa(e.ID), e.At.UTC().Format(time.RFC3339Nano), actor, e.ActorName, e.Action, e.TargetType, e.TargetID, e.Outcome, e.IP, string(detail)}
			for i := range rec {
				rec[i] = csvSafe(rec[i])
			}
			err = cw.Write(rec)
		}
		if err != nil {
			return nil // the client went away
		}
	}
	if err := rows.Err(); err != nil {
		s.abort("audit export", err)
	}
	cw.Flush()
	return nil
}

// abort cuts a streamed reply short. The status is already sent, so this is the only way to keep a partial file from
// looking complete.
func (s *service) abort(what string, err error) {
	s.app.Log.Error(what+" failed", "err", err)
	panic(http.ErrAbortHandler)
}
