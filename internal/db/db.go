// Package db opens the pool and applies the embedded migrations.
package db

import (
	"context"
	"embed"
	"fmt"
	"io/fs"
	"net"
	"sort"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

//go:embed migrations/*.sql
var migrations embed.FS

// A database whose machine loses its power does not say goodbye: packets to it are simply not answered. Without limits
// a new connection then waits two minutes and an open one up to fifteen, long after another database has taken over.
const (
	connectWithin = 5 * time.Second
	silentFor     = 15 * time.Second // give up on an open connection when what we sent is not acknowledged for this long
)

func limits(c *pgconn.Config) {
	if c.ConnectTimeout == 0 { // connect_timeout in the URL wins
		c.ConnectTimeout = connectWithin
	}
	d := net.Dialer{Timeout: c.ConnectTimeout, KeepAliveConfig: net.KeepAliveConfig{Enable: true, Idle: 10 * time.Second, Interval: 5 * time.Second, Count: 2}, Control: giveUpAfter(silentFor)}
	c.DialFunc = d.DialContext
}

// Connect opens a single connection with the same limits, for LISTEN.
func Connect(ctx context.Context, dsn string) (*pgx.Conn, error) {
	cfg, err := pgx.ParseConfig(dsn)
	if err != nil {
		return nil, fmt.Errorf("database url: %w", err)
	}
	limits(&cfg.Config)
	return pgx.ConnectConfig(ctx, cfg)
}

func Open(ctx context.Context, dsn string, maxConns int32) (*pgxpool.Pool, error) {
	cfg, err := pgxpool.ParseConfig(dsn)
	if err != nil {
		return nil, fmt.Errorf("database url: %w", err)
	}
	limits(&cfg.ConnConfig.Config)
	cfg.PingTimeout = 2 * time.Second // the pool checks a connection that was idle before it hands it out
	cfg.MaxConns = maxConns
	cfg.MaxConnLifetime = 30 * time.Minute
	cfg.MaxConnLifetimeJitter = 5 * time.Minute // rolling failover should not cause a reconnect storm
	cfg.HealthCheckPeriod = 15 * time.Second
	cfg.ConnConfig.RuntimeParams["application_name"] = "muster"
	return pgxpool.NewWithConfig(ctx, cfg)
}

// Migrate applies pending files, each in its own transaction, under an advisory lock so concurrent pods are safe.
//
// A file whose first line is "-- live" runs statement by statement outside a transaction, so that it can build indexes
// CONCURRENTLY and change a big table in small batches while an older server is still in use. If it is interrupted it
// starts again from the top, so every statement in it must be safe to run twice. A statement under a line "-- repeat"
// runs until it changes nothing.
func Migrate(ctx context.Context, pool *pgxpool.Pool) (applied []string, err error) {
	conn, err := pool.Acquire(ctx)
	if err != nil {
		return nil, err
	}
	defer conn.Release()
	if _, err = conn.Exec(ctx, `SELECT pg_advisory_lock(727274)`); err != nil {
		return nil, err
	}
	defer conn.Exec(context.WithoutCancel(ctx), `SELECT pg_advisory_unlock(727274)`)
	if _, err = conn.Exec(ctx, `CREATE TABLE IF NOT EXISTS schema_migrations (name text PRIMARY KEY, applied_at timestamptz NOT NULL DEFAULT now())`); err != nil {
		return nil, err
	}
	names, _ := fs.Glob(migrations, "migrations/*.sql")
	sort.Strings(names)
	for _, n := range names {
		var done bool
		if err = conn.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM schema_migrations WHERE name=$1)`, n).Scan(&done); err != nil {
			return
		}
		if done {
			continue
		}
		sql, _ := migrations.ReadFile(n)
		live := strings.HasPrefix(string(sql), "-- live\n")
		if live {
			if err = runLive(ctx, conn, string(sql)); err != nil {
				return applied, fmt.Errorf("migration %s: %w", n, err)
			}
		}
		err = pgx.BeginFunc(ctx, conn, func(tx pgx.Tx) error {
			if !live {
				if _, err := tx.Exec(ctx, string(sql)); err != nil {
					return err
				}
			}
			_, err := tx.Exec(ctx, `INSERT INTO schema_migrations(name) VALUES($1)`, n)
			return err
		})
		if err != nil {
			return applied, fmt.Errorf("migration %s: %w", n, err)
		}
		applied = append(applied, n)
	}
	return applied, nil
}

func runLive(ctx context.Context, conn *pgxpool.Conn, sql string) error {
	for _, part := range strings.SplitAfter(sql, ";\n") {
		repeat := strings.Contains("\n"+part, "\n-- repeat\n")
		for {
			tag, err := conn.Exec(ctx, part)
			if err != nil {
				return err
			}
			if !repeat || tag.RowsAffected() == 0 {
				break
			}
		}
	}
	return nil
}

// Pending reports whether this binary knows migrations the database lacks. Readiness uses it.
func Pending(ctx context.Context, pool *pgxpool.Pool) (int, error) {
	names, _ := fs.Glob(migrations, "migrations/*.sql")
	var have int
	err := pool.QueryRow(ctx, `SELECT count(*) FROM schema_migrations WHERE name = ANY($1)`, names).Scan(&have)
	return len(names) - have, err
}
