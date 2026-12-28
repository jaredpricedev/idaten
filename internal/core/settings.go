package core

import (
	"context"
	"encoding/json"
	"errors"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
)

type settingsCache struct {
	mu sync.RWMutex
	m  map[string]json.RawMessage
	at time.Time
}

func (s *settingsCache) drop() { s.mu.Lock(); s.m = nil; s.mu.Unlock() }

// get leaves into untouched when the key is unset, so callers preload defaults.
func (s *settingsCache) get(ctx context.Context, a *App, key string, into any) error {
	s.mu.RLock()
	m, at := s.m, s.at
	s.mu.RUnlock()
	if m == nil || time.Since(at) > time.Minute {
		rows, err := a.DB.Query(ctx, `SELECT key,value FROM settings`)
		if err != nil {
			return err
		}
		m = map[string]json.RawMessage{}
		var k string
		var v json.RawMessage
		if _, err = pgx.ForEachRow(rows, []any{&k, &v}, func() error { m[k] = append(json.RawMessage(nil), v...); return nil }); err != nil {
			return err
		}
		s.mu.Lock()
		s.m, s.at = m, time.Now()
		s.mu.Unlock()
	}
	if v, ok := m[key]; ok {
		return json.Unmarshal(v, into)
	}
	return nil
}

var ErrNoRows = pgx.ErrNoRows

func IsNoRows(err error) bool { return errors.Is(err, pgx.ErrNoRows) }
