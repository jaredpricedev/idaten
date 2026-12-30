package main

// The Jira REST client: Data Center v2 with a personal access token, or Jira Cloud (also /rest/api/2, so bodies stay
// plain text). Calls time out after five seconds and a circuit breaker stops a dead Jira from slowing anything else.

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
)

var errJiraDown = errors.New("jira is not reachable")

// jiraErr is an answer from Jira that refused the request.
type jiraErr struct {
	Status int
	Msgs   []string
	Fields map[string]string
}

func (e *jiraErr) Error() string { return fmt.Sprintf("jira %d: %s", e.Status, e.text()) }
func (e *jiraErr) text() string {
	out := slices.Clone(e.Msgs)
	keys := make([]string, 0, len(e.Fields))
	for k := range e.Fields {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	for _, k := range keys {
		out = append(out, e.Fields[k])
	}
	if len(out) == 0 {
		return http.StatusText(e.Status)
	}
	return strings.Join(out, " ")
}

func jiraStatusOf(err error) int {
	var e *jiraErr
	if errors.As(err, &e) {
		return e.Status
	}
	return 0
}

// jiraBreaker opens after three failures in a row and lets one probe through once the pause is over.
type jiraBreaker struct {
	mu    sync.Mutex
	fails int
	until time.Time
}

const jiraPause = 20 * time.Second

func (b *jiraBreaker) allow() bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	if time.Now().Before(b.until) {
		return false
	}
	if b.fails >= 3 {
		b.until = time.Now().Add(jiraPause) // this caller is the probe; others keep waiting
	}
	return true
}
func (b *jiraBreaker) open() bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	return time.Now().Before(b.until)
}
func (b *jiraBreaker) report(ok bool, pause time.Duration) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if ok {
		b.fails, b.until = 0, time.Time{}
		return
	}
	b.fails++
	if b.fails >= 3 || pause > 0 {
		b.until = time.Now().Add(max(pause, jiraPause))
	}
}

type jiraClient struct {
	base    string
	cloud   bool
	http    *http.Client
	breaker jiraBreaker
}

// call sends one request. path starts after /rest/api/2.
func (j *jiraClient) call(ctx context.Context, token, method, path string, body, out any) error {
	if !j.breaker.allow() {
		return errJiraDown
	}
	var rd io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return err
		}
		rd = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, j.base+"/rest/api/2"+path, rd)
	if err != nil {
		return err
	}
	if j.cloud && strings.Contains(token, ":") {
		req.Header.Set("Authorization", "Basic "+base64.StdEncoding.EncodeToString([]byte(token)))
	} else {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	req.Header.Set("Accept", "application/json")
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if method != http.MethodGet {
		req.Header.Set("X-Atlassian-Token", "no-check")
	}
	res, err := j.http.Do(req)
	if err != nil {
		if errors.Is(ctx.Err(), context.Canceled) {
			return ctx.Err() // the person went away; that says nothing about Jira
		}
		j.breaker.report(false, 0)
		return errJiraDown
	}
	defer res.Body.Close()
	data, err := io.ReadAll(io.LimitReader(res.Body, 16<<20))
	if err != nil {
		j.breaker.report(false, 0)
		return errJiraDown
	}
	switch res.StatusCode {
	case 429:
		s, _ := strconv.Atoi(res.Header.Get("Retry-After"))
		j.breaker.report(false, time.Duration(min(s, 120))*time.Second)
		return errJiraDown
	case 502, 503, 504:
		j.breaker.report(false, 0)
		return errJiraDown
	}
	j.breaker.report(true, 0)
	if res.StatusCode >= 500 {
		return errJiraDown
	}
	if res.StatusCode >= 300 {
		e := &jiraErr{Status: res.StatusCode}
		var p struct {
			ErrorMessages []string          `json:"errorMessages"`
			Errors        map[string]string `json:"errors"`
		}
		if json.Unmarshal(data, &p) == nil {
			e.Msgs, e.Fields = p.ErrorMessages, p.Errors
		}
		return e
	}
	if out != nil && len(data) > 0 {
		if err := json.Unmarshal(data, out); err != nil {
			return fmt.Errorf("jira sent an answer that is not JSON for %s %s: %w", method, path, err)
		}
	}
	return nil
}
