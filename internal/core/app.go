// Package core holds what every feature shares: the application, request context, permissions, events and jobs.
// Feature packages expose Register(app) and talk to each other only through core or the database.
package core

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"log/slog"
	"net/http"
	"sync"
	"sync/atomic"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
	"idaten/internal/config"
)

type App struct {
	Cfg      *config.Config
	DB       *pgxpool.Pool
	Log      *slog.Logger
	Mux      *http.ServeMux
	Routes   []string // every pattern given to Handle, so that a test can try them all
	Blobs    Blobs
	Metrics  *Metrics
	Messages Messages // set by chat
	// Authenticate resolves the caller from a cookie or bearer token. Set by auth.
	Authenticate func(r *http.Request) (*User, *Session, error)
	// OnSocket registers handlers for frames a browser sends over the socket. Set by ws.
	OnSocket func(frame string, h SocketHandler)
	// LiveCredentials returns which of these session and token ids still work. Set by auth; ws closes the sockets of the rest.
	LiveCredentials func(ctx context.Context, sessions, tokens []ID) (map[ID]bool, error)
	// ListenerReady reports whether this pod receives events. Set by ws; nil outside a server.
	ListenerReady func() bool
	Draining      atomic.Bool

	settings settingsCache
	jobs     []job
	jobSlots chan struct{} // a job holds one connection and uses more, so only some may run at once
	limits   limiter
	xop      *http.CrossOriginProtection
	aead     cipher.AEAD
	wg       sync.WaitGroup
}

func New(cfg *config.Config, pool *pgxpool.Pool, log *slog.Logger) (*App, error) {
	a := &App{Cfg: cfg, DB: pool, Log: log, Mux: http.NewServeMux(), Metrics: newMetrics(), xop: http.NewCrossOriginProtection(),
		jobSlots: make(chan struct{}, max(1, int(cfg.DBMaxConns)/2))}
	if err := a.xop.AddTrustedOrigin(cfg.PublicURL.Scheme + "://" + cfg.PublicURL.Host); err != nil {
		return nil, err
	}
	blk, err := aes.NewCipher(cfg.EncryptionKey)
	if err != nil {
		return nil, err
	}
	a.aead, err = cipher.NewGCMWithRandomNonce(blk) // FIPS-approved: the module generates the nonce
	return a, err
}

// Seal encrypts a secret for storage; label binds it to its column so values cannot be swapped between uses.
func (a *App) Seal(label, plain string) []byte {
	return a.aead.Seal(nil, nil, []byte(plain), []byte(label))
}
func (a *App) Open(label string, sealed []byte) (string, error) {
	b, err := a.aead.Open(nil, nil, sealed, []byte(label))
	return string(b), err
}

// Token returns a random secret and the hash to store for it.
func Token(prefix string) (secret string, hash []byte) {
	b := make([]byte, 32)
	rand.Read(b)
	secret = prefix + base64.RawURLEncoding.EncodeToString(b)
	return secret, HashToken(secret)
}
func HashToken(s string) []byte { h := sha256.Sum256([]byte(s)); return h[:] }

// Tx is a transaction that can publish events. Events reach clients only if it commits.
type Tx struct {
	pgx.Tx
	locked bool
}

const eventLock = 727275

// LockOrder serialises event publication. Message sequence numbers and event ids are drawn while it is held, so commit
// order equals id order and a client resuming from id N can never miss a lower id. Do slow work before calling it.
func (t *Tx) LockOrder(ctx context.Context) error {
	if t.locked {
		return nil
	}
	_, err := t.Exec(ctx, lockSQL, eventLock)
	t.locked = err == nil
	return err
}

// Everyone who publishes waits for the holder, so the holder's transaction gets firm limits: it cannot sit behind a
// row lock, run a slow statement, or stay open when its pod is cut off.
const lockSQL = `WITH w AS MATERIALIZED (SELECT set_config('lock_timeout','20s',true)), l AS MATERIALIZED (SELECT pg_advisory_xact_lock($1) FROM w)
	SELECT set_config('lock_timeout','5s',true), set_config('statement_timeout','30s',true), set_config('idle_in_transaction_session_timeout','30s',true) FROM l`

// LockOrderThen takes the lock and runs one query under it in the same round trip, so the lock is held for less time.
func (t *Tx) LockOrderThen(ctx context.Context, sql string, args []any, dest ...any) error {
	b := &pgx.Batch{}
	if !t.locked {
		b.Queue(lockSQL, eventLock)
	}
	b.Queue(sql, args...).QueryRow(func(r pgx.Row) error { return r.Scan(dest...) })
	err := t.SendBatch(ctx, b).Close()
	t.locked = t.locked || err == nil
	return err
}

// Writes collects statements and sends them in one round trip. While the event lock is held everybody else who
// publishes is waiting, and each separate statement would add a trip to the database to that wait. Nothing has happened
// until Send returns, so a statement here cannot use the result of another.
type Writes struct {
	b pgx.Batch
	t *Tx
}

func (t *Tx) Writes() *Writes { return &Writes{t: t} }

// Exec queues a statement. It has the shape of Tx.Exec so that the same helper can write either way; the tag is empty.
func (w *Writes) Exec(_ context.Context, sql string, args ...any) (pgconn.CommandTag, error) {
	w.b.Queue(sql, args...)
	return pgconn.CommandTag{}, nil
}

// Need queues a statement that must change exactly n rows, or everything fails with err.
func (w *Writes) Need(n int64, err error, sql string, args ...any) {
	w.b.Queue(sql, args...).Exec(func(tag pgconn.CommandTag) error {
		if tag.RowsAffected() != n {
			return err
		}
		return nil
	})
}

func (w *Writes) Emit(to Audience, typ string, data any) {
	w.b.Queue(emitSQL, typ, to.Kind, nullID(to.Target), nullID(to.Except), data)
}

func (w *Writes) Send(ctx context.Context) error {
	if err := w.t.LockOrder(ctx); err != nil {
		return err
	}
	return w.t.SendBatch(ctx, &w.b).Close()
}

// Execer is a transaction, or statements being collected for one.
type Execer interface {
	Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error)
}

const emitSQL = `WITH e AS (INSERT INTO events(type,audience,target,except_user,data) VALUES($1,$2,$3,$4,$5) RETURNING id) SELECT pg_notify('idaten_ev', '') FROM e`

type Audience struct {
	Kind   string
	Target ID
	Except ID
}

func ToUser(id ID) Audience    { return Audience{Kind: "user", Target: id} }
func ToChannel(id ID) Audience { return Audience{Kind: "channel", Target: id} }
func ToTeam(id ID) Audience    { return Audience{Kind: "team", Target: id} }
func ToAll() Audience          { return Audience{Kind: "all"} }

// Emit appends to the durable event log. data must be JSON-serialisable and must not contain anything
// that some members of the audience may not see (see Message.Redacted for burn-on-read).
func (t *Tx) Emit(ctx context.Context, to Audience, typ string, data any) error {
	if err := t.LockOrder(ctx); err != nil {
		return err
	}
	if data == nil {
		data = struct{}{}
	}
	_, err := t.Exec(ctx, emitSQL, typ, to.Kind, nullID(to.Target), nullID(to.Except), data)
	return err
}

func (a *App) Tx(ctx context.Context, fn func(tx *Tx) error) error {
	return pgx.BeginFunc(ctx, a.DB, func(tx pgx.Tx) error { return fn(&Tx{Tx: tx}) })
}

// Emit publishes one event outside any other transaction.
func (a *App) Emit(ctx context.Context, to Audience, typ string, data any) error {
	return a.Tx(ctx, func(tx *Tx) error { return tx.Emit(ctx, to, typ, data) })
}

type SocketHandler func(ctx context.Context, u *User, connID string, data []byte)

// ───────── background jobs

type job struct {
	name  string
	every time.Duration
	fn    func(context.Context) error
}

// Job runs fn about every interval, on one pod at a time across the cluster.
func (a *App) Job(name string, every time.Duration, fn func(context.Context) error) {
	a.jobs = append(a.jobs, job{name, every, fn})
}

func (a *App) RunJobs(ctx context.Context) {
	for _, j := range a.jobs {
		a.wg.Add(1)
		go func() {
			defer a.wg.Done()
			t := time.NewTicker(j.every)
			defer t.Stop()
			for {
				a.runJob(ctx, j)
				select {
				case <-ctx.Done():
					return
				case <-t.C:
				}
			}
		}()
	}
}
func (a *App) runJob(ctx context.Context, j job) {
	defer func() {
		if p := recover(); p != nil {
			a.Log.Error("job panicked", "job", j.name, "panic", p)
		}
	}()
	select {
	case a.jobSlots <- struct{}{}:
		defer func() { <-a.jobSlots }()
	case <-ctx.Done():
		return
	}
	// A row lock with SKIP LOCKED is the leader election: no lease to expire, and it survives a pooler.
	if _, err := a.DB.Exec(ctx, `INSERT INTO job_state(name) VALUES($1) ON CONFLICT DO NOTHING`, j.name); err != nil {
		return
	}
	tx, err := a.DB.Begin(ctx)
	if err != nil {
		return
	}
	defer tx.Rollback(context.WithoutCancel(ctx))
	var ok bool
	err = tx.QueryRow(ctx, `SELECT last_run_at IS NULL OR last_run_at <= now() - make_interval(secs => $2::float8) FROM job_state WHERE name=$1 FOR UPDATE SKIP LOCKED`, j.name, j.every.Seconds()*0.9).Scan(&ok)
	if err != nil || !ok {
		return
	}
	start := time.Now()
	err = j.fn(ctx)
	msg := ""
	if err != nil && !errors.Is(err, context.Canceled) {
		msg = err.Error()
		a.Log.Error("job failed", "job", j.name, "err", err)
	}
	a.Metrics.Observe("idaten_job_duration_seconds", time.Since(start).Seconds(), "job", j.name)
	if msg != "" {
		a.Metrics.Inc("idaten_job_failures_total", "job", j.name)
	}
	if _, err := tx.Exec(ctx, `UPDATE job_state SET last_run_at=now(), last_error=$2 WHERE name=$1`, j.name, msg); err == nil {
		tx.Commit(ctx)
	}
}

// Go runs background work that shutdown waits for.
func (a *App) Go(fn func()) {
	a.wg.Add(1)
	go func() {
		defer a.wg.Done()
		defer func() {
			if p := recover(); p != nil {
				a.Log.Error("background panic", "panic", p)
			}
		}()
		fn()
	}()
}
func (a *App) Wait() { a.wg.Wait() }
