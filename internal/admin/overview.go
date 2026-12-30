package admin

import (
	"cmp"
	"context"
	"fmt"
	"net/http"
	"sync"
	"time"

	"idaten/internal/core"
)

type health struct {
	Name   string `json:"name"`
	OK     bool   `json:"ok"`
	Off    bool   `json:"off"` // not set up, which is a choice and not a fault
	Detail string `json:"detail"`
}
type pod struct {
	Name      string    `json:"name"`
	Users     int       `json:"users"`
	UpdatedAt time.Time `json:"updatedAt"`
}
type jobState struct {
	Name      string     `json:"name"`
	LastRunAt *time.Time `json:"lastRunAt"`
	LastError string     `json:"lastError"`
}
type dayCount struct {
	Day   string `json:"day"`
	Count int64  `json:"count"`
}
type counts struct {
	Users         int64 `json:"users"`
	ActiveToday   int64 `json:"activeToday"`
	Teams         int64 `json:"teams"`
	Channels      int64 `json:"channels"`
	Messages      int64 `json:"messages"`
	MessagesToday int64 `json:"messagesToday"`
	Files         int64 `json:"files"`
	StorageBytes  int64 `json:"storageBytes"`
	DatabaseBytes int64 `json:"databaseBytes"`
}

// exactBelow: tables smaller than this are counted; larger ones use the planner's estimate.
const exactBelow = 100_000

func (s *service) estimate(ctx context.Context, table string) (int64, error) {
	var n int64
	if err := s.app.DB.QueryRow(ctx, `SELECT reltuples::bigint FROM pg_class WHERE oid=$1::regclass`, table).Scan(&n); err != nil {
		return 0, err
	}
	if n >= exactBelow {
		return n, nil
	}
	err := s.app.DB.QueryRow(ctx, `SELECT count(*) FROM `+table).Scan(&n)
	return n, err
}

func (s *service) overview(c *core.Ctx) error {
	ctx := c.Context()
	var n counts
	db := s.app.DB
	zone := cmp.Or(c.User.Timezone, "UTC") // "today" is the reader's
	err := db.QueryRow(ctx, `SELECT
		(SELECT count(*) FROM users WHERE kind='person' AND deactivated_at IS NULL),
		(SELECT count(*) FROM users WHERE kind='person' AND last_active_at >= date_trunc('day',now(),$1)),
		(SELECT count(*) FROM teams WHERE archived_at IS NULL),
		(SELECT count(*) FROM channels WHERE team_id IS NOT NULL AND archived_at IS NULL),
		(SELECT count(*) FROM messages WHERE created_at >= date_trunc('day',now(),$1)),
		pg_database_size(current_database())`, zone).Scan(&n.Users, &n.ActiveToday, &n.Teams, &n.Channels, &n.MessagesToday, &n.DatabaseBytes)
	if err != nil {
		return err
	}
	if n.Messages, err = s.estimate(ctx, "messages"); err != nil {
		return err
	}
	if n.Files, err = s.estimate(ctx, "files"); err != nil {
		return err
	}
	// Above the threshold, scale a 1% sample instead of reading every row.
	sum := `SELECT COALESCE(sum(size),0)::bigint FROM files WHERE storage_key<>''`
	if n.Files >= exactBelow {
		sum = `SELECT COALESCE(sum(size)*100,0)::bigint FROM files TABLESAMPLE SYSTEM (1) WHERE storage_key<>''`
	}
	if err := db.QueryRow(ctx, sum).Scan(&n.StorageBytes); err != nil {
		return err
	}
	// A pod appears while people are connected to it; this one always appears.
	pods, err := collect(ctx, db, func(p *pod) []any { return []any{&p.Name, &p.Users, &p.UpdatedAt} },
		`SELECT pod, count(*) FILTER (WHERE count>0), max(updated_at) FROM connections WHERE updated_at > now() - interval '75 seconds' GROUP BY pod
		 UNION ALL SELECT $1, 0, now() WHERE NOT EXISTS(SELECT 1 FROM connections WHERE pod=$1 AND updated_at > now() - interval '75 seconds') ORDER BY 1`, s.app.Cfg.PodName)
	if err != nil {
		return err
	}
	jobs, err := collect(ctx, db, func(j *jobState) []any { return []any{&j.Name, &j.LastRunAt, &j.LastError} }, `SELECT name,last_run_at,last_error FROM job_state ORDER BY name`)
	if err != nil {
		return err
	}
	days, err := collect(ctx, db, func(d *dayCount) []any { return []any{&d.Day, &d.Count} }, `SELECT to_char(d,'YYYY-MM-DD'), COALESCE(x.n,0)
		FROM generate_series((now() AT TIME ZONE $1)::date - 29, (now() AT TIME ZONE $1)::date, interval '1 day') d
		LEFT JOIN (SELECT (created_at AT TIME ZONE $1)::date AS day, count(*) AS n FROM messages WHERE created_at >= date_trunc('day',now(),$1) - interval '29 days' GROUP BY 1) x ON x.day=d::date
		ORDER BY 1`, zone)
	if err != nil {
		return err
	}
	return c.OK(map[string]any{"version": core.Version, "fips": fipsEnabled(), "pods": pods, "counts": n, "health": s.health(ctx), "jobs": jobs, "messagesByDay": days})
}

// health runs every check at once, each with two seconds.
func (s *service) health(ctx context.Context) []health {
	cfg := s.app.Cfg
	checks := []struct {
		name string
		off  bool
		fn   func(context.Context) (bool, string)
	}{
		{"Database", false, func(ctx context.Context) (bool, string) {
			if err := s.app.DB.Ping(ctx); err != nil {
				return false, "Cannot reach the database: " + err.Error()
			}
			return true, "Reachable"
		}},
		{"Event listener", false, func(context.Context) (bool, string) {
			if s.app.ListenerReady == nil || !s.app.ListenerReady() {
				return false, "This pod is not receiving events. Check IDATEN_DATABASE_LISTEN_URL points past the connection pooler."
			}
			return true, "Attached"
		}},
		{"File storage", false, func(ctx context.Context) (bool, string) {
			if s.app.Blobs == nil {
				return false, "No storage is configured."
			}
			if err := s.app.Blobs.Check(ctx); err != nil {
				return false, err.Error()
			}
			return true, "Writable"
		}},
		{"Keycloak", cfg.OIDC.Issuer == "", func(ctx context.Context) (bool, string) {
			if cfg.OIDC.Issuer == "" {
				return true, "Not set up, so people sign in with a password here"
			}
			base := cfg.OIDC.Issuer
			if cfg.OIDC.InternalURL != "" {
				base = cfg.OIDC.InternalURL
			}
			return reach(ctx, cfg.OIDC.CAFile, base+"/.well-known/openid-configuration")
		}},
		{"Jira", cfg.Jira.URL == "", func(ctx context.Context) (bool, string) {
			if cfg.Jira.URL == "" {
				return true, "Not set up"
			}
			ok, detail := reach(ctx, cfg.Jira.CAFile, cfg.Jira.URL+"/status")
			if !ok { // Jira Cloud and some proxies do not serve /status; the API itself always answers, if only to refuse
				return reach(ctx, cfg.Jira.CAFile, cfg.Jira.URL+"/rest/api/2/myself")
			}
			return ok, detail
		}},
		{"Email", cfg.SMTP.Host == "", func(context.Context) (bool, string) {
			if cfg.SMTP.Host == "" {
				return true, "Not set up, so nothing is sent by email"
			}
			return true, fmt.Sprintf("Configured: %s:%d", cfg.SMTP.Host, cfg.SMTP.Port)
		}},
	}
	out := make([]health, len(checks))
	var wg sync.WaitGroup
	for i, ch := range checks {
		wg.Add(1)
		go func() {
			defer wg.Done()
			cctx, cancel := context.WithTimeout(ctx, 2*time.Second)
			defer cancel()
			done := make(chan health, 1)
			go func() {
				ok, detail := ch.fn(cctx)
				done <- health{ch.name, ok, ch.off, detail}
			}()
			select {
			case out[i] = <-done:
			case <-cctx.Done():
				out[i] = health{ch.name, false, false, "No answer within 2 seconds"}
			}
		}()
	}
	wg.Wait()
	return out
}

func reach(ctx context.Context, caFile, url string) (bool, string) {
	cl, err := core.TrustedClient(caFile, 2*time.Second)
	if err != nil {
		return false, err.Error()
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return false, err.Error()
	}
	res, err := cl.Do(req)
	if err != nil {
		return false, err.Error()
	}
	res.Body.Close()
	// A login wall (401/403) still shows the service is up.
	if res.StatusCode >= 500 || res.StatusCode == http.StatusNotFound {
		return false, "Answered " + res.Status
	}
	return true, "Reachable"
}
