package core_test

import (
	"context"
	"io"
	"net/http"
	"net/netip"
	"strings"
	"testing"
	"time"

	"idaten/internal/core"
	"idaten/internal/core/coretest"
)

func TestInternalAddressesInEverySpelling(t *testing.T) {
	e := coretest.New(t)
	e.App.Cfg.BlockedNetworks = []netip.Prefix{netip.MustParsePrefix("11.0.0.0/8")}
	for addr, internal := range map[string]bool{
		"127.0.0.1": true, "::1": true, "::1%lo": true, "fe80::1%eth0": true, "::ffff:10.0.0.1": true, "169.254.169.254": true, "::7f00:1": true,
		"64:ff9b::a00:1": true, "64:ff9b:1::a00:1": true, "2002:a00:1::": true, "fec0::1": true, "fd00::1": true, "11.2.3.4": true, "::ffff:11.2.3.4": true,
		"8.8.8.8": false, "2606:4700::1111": false, "12.0.0.1": false,
	} {
		if got := e.App.InternalAddress(netip.MustParseAddr(addr)); got != internal {
			t.Errorf("%s: internal %v", addr, got)
		}
	}
}

// One transaction that holds the event lock and waits for a row must give up, or everyone who posts waits with it.
func TestEventLockHolderDoesNotWaitForever(t *testing.T) {
	e := coretest.New(t)
	ctx := context.Background()
	u := e.User("ann")
	blocker, err := e.App.DB.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer blocker.Rollback(ctx)
	if _, err := blocker.Exec(ctx, `SELECT 1 FROM users WHERE id=$1 FOR UPDATE`, u.ID); err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	holding := make(chan struct{})
	stuck := make(chan error, 1)
	go func() {
		stuck <- e.App.Tx(ctx, func(tx *core.Tx) error {
			if err := tx.LockOrder(ctx); err != nil {
				return err
			}
			close(holding)
			_, err := tx.Exec(ctx, `UPDATE users SET title='x' WHERE id=$1`, u.ID)
			return err
		})
	}()
	<-holding
	if err := e.App.Emit(ctx, core.ToAll(), "after", nil); err != nil {
		t.Fatal("others could not publish:", err)
	}
	if d := time.Since(start); d > 10*time.Second {
		t.Fatalf("everyone waited %s for one stuck transaction", d)
	}
	if err := <-stuck; err == nil {
		t.Fatal("the stuck update succeeded under someone else's row lock")
	}
}

func TestAbortedStreamIsNotAWholeFile(t *testing.T) {
	e := coretest.New(t, func(a *core.App) {
		a.Handle("GET /api/v1/stream", func(c *core.Ctx) error {
			io.WriteString(c.W, strings.Repeat("row\n", 10000))
			panic(http.ErrAbortHandler)
		}, core.Public())
	})
	res, err := http.Get(e.Srv.URL + "/api/v1/stream")
	if err == nil {
		_, err = io.ReadAll(res.Body)
		res.Body.Close()
	}
	if err == nil {
		t.Fatal("a cut-off download looked complete")
	}
}

func TestOnePersonCannotFloodAndBadTextIsRefused(t *testing.T) {
	e := coretest.New(t, func(a *core.App) {
		a.Cfg.RequestsPerMinute = 20
		a.Handle("GET /api/v1/x", func(c *core.Ctx) error {
			var n int
			return a.DB.QueryRow(c.Context(), `SELECT count(*) FROM users WHERE username=$1`, c.Query("q")).Scan(&n)
		})
	})
	ann, bob := e.User("ann"), e.User("bob")
	if got := e.Do(bob, "GET", "/x?q=%00", nil, nil); got != 400 {
		t.Errorf("a NUL byte gave %d", got)
	}
	got := 0
	for range 30 {
		got = e.Do(ann, "GET", "/x", nil, nil)
	}
	if got != 429 || e.Do(bob, "GET", "/x", nil, nil) != 200 {
		t.Fatalf("ann's flood ended with %d", got)
	}
}

func TestAuditLogRefusesDeletion(t *testing.T) {
	e := coretest.New(t)
	ctx := context.Background()
	e.Exec(`INSERT INTO audit_log(action,at) VALUES('new',now()),('old',now()-interval '100 days')`)
	for _, q := range []string{`DELETE FROM audit_log`, `TRUNCATE audit_log`, `DELETE FROM audit_log WHERE action='old'`} {
		if _, err := e.App.DB.Exec(ctx, q); err == nil {
			t.Errorf("%s worked", q)
		}
	}
	err := e.App.Tx(ctx, func(tx *core.Tx) error {
		if _, err := tx.Exec(ctx, `SELECT set_config('idaten.audit_retention','on',true)`); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, `DELETE FROM audit_log WHERE action='new'`)
		return err
	})
	if err == nil {
		t.Error("the retention switch deleted a new entry")
	}
	// The job may delete old entries, also while a pod from before the app was renamed still runs it.
	for _, name := range []string{"idaten", "muster"} {
		if err := e.App.Tx(ctx, func(tx *core.Tx) error {
			if _, err := tx.Exec(ctx, `SELECT set_config($1,'on',true)`, name+".audit_retention"); err != nil {
				return err
			}
			tag, err := tx.Exec(ctx, `DELETE FROM audit_log WHERE action='old'`)
			if err == nil && tag.RowsAffected() != 1 {
				t.Errorf("%s: %d old entries deleted", name, tag.RowsAffected())
			}
			return err
		}); err != nil {
			t.Errorf("%s: %v", name, err)
		}
		e.Exec(`INSERT INTO audit_log(action,at) VALUES('old',now()-interval '100 days')`)
	}
}
