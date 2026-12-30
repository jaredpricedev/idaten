package auth

import (
	"context"
	"crypto/pbkdf2"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"net/mail"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"unicode/utf8"

	"idaten/internal/core"
)

const (
	iterations    = 600_000
	minPassword   = 15
	freeAttempts  = 5   // wrong passwords allowed before a delay starts
	firstLock     = 30  // seconds; doubles with each further attempt
	longestLock   = 900 // seconds
	maxCredential = 1024
)

func hashPassword(password string, salt []byte, iter int) ([]byte, error) {
	return pbkdf2.Key(sha256.New, password, salt, iter, 32)
}

func encodePassword(password string) (string, error) {
	salt := make([]byte, 16)
	rand.Read(salt)
	h, err := hashPassword(password, salt, iterations)
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("pbkdf2-sha256$%d$%s$%s", iterations, base64.RawStdEncoding.EncodeToString(salt), base64.RawStdEncoding.EncodeToString(h)), nil
}

// dummyHash stands in for accounts that do not exist, so that they take as long to refuse.
var dummyHash = sync.OnceValue(func() string {
	h, _ := encodePassword(rand.Text())
	return h
})

func checkPassword(encoded, password string) bool {
	parts := strings.Split(encoded, "$")
	if len(parts) != 4 || parts[0] != "pbkdf2-sha256" {
		return false
	}
	iter, err := strconv.Atoi(parts[1])
	salt, err1 := base64.RawStdEncoding.DecodeString(parts[2])
	want, err2 := base64.RawStdEncoding.DecodeString(parts[3])
	if err != nil || err1 != nil || err2 != nil || iter < 1 || iter > 10_000_000 {
		return false
	}
	got, err := hashPassword(password, salt, iter)
	return err == nil && subtle.ConstantTimeCompare(got, want) == 1
}

func (s *service) localLogin(c *core.Ctx) error {
	if !s.app.Cfg.LocalLogin {
		return core.NotFound("Password sign-in")
	}
	var in struct{ Username, Password string }
	if err := c.Bind(&in); err != nil {
		return err
	}
	name := strings.ToLower(strings.TrimSpace(in.Username))
	wrong := &core.Error{Status: 401, Code: "unauthenticated", Msg: "The username or password is wrong."}
	if name == "" || len(name) > 128 || in.Password == "" || len(in.Password) > maxCredential {
		return wrong
	}
	ctx := c.Context()
	// The attempt is counted before the password is checked, so parallel guesses cannot outrun the lock.
	// It is counted for names that do not exist too, so the lock reveals nothing.
	var failures int
	err := s.app.DB.QueryRow(ctx, `INSERT INTO auth_login_attempts AS a(username,failures) VALUES($1,1) ON CONFLICT (username) DO UPDATE SET
		failures=a.failures+1, last_at=now(),
		locked_until=CASE WHEN a.failures+1>=$2 THEN now()+make_interval(secs=>least($3*power(2,least(a.failures+1-$2,10)),$4)) END
		WHERE a.locked_until IS NULL OR a.locked_until<=now() RETURNING failures`, name, freeAttempts, firstLock, longestLock).Scan(&failures)
	if core.IsNoRows(err) {
		s.app.Audit(c, "login", "user", "", map[string]any{"method": "local", "username": name, "reason": "locked"}, "denied")
		return &core.Error{Status: 429, Code: "rate_limited", Msg: "Too many wrong passwords for this name. Wait a few minutes and try again."}
	}
	if err != nil {
		return err
	}
	var uid core.ID
	var stored string
	err = s.app.DB.QueryRow(ctx, `SELECT id,password_hash FROM users WHERE username=$1 AND auth_source='local' AND password_hash IS NOT NULL AND deactivated_at IS NULL`, name).Scan(&uid, &stored)
	if core.IsNoRows(err) {
		uid, stored = core.ID{}, dummyHash()
	} else if err != nil {
		return err
	}
	select {
	case s.hash <- struct{}{}:
	case <-ctx.Done():
		return ctx.Err()
	}
	ok := checkPassword(stored, in.Password)
	<-s.hash
	if !ok || uid.IsZero() {
		s.app.Audit(c, "login", "user", "", map[string]any{"method": "local", "username": name}, "failure")
		s.app.Metrics.Inc("idaten_auth_logins_total", "method", "local", "outcome", "failure")
		return wrong
	}
	if _, err := s.app.DB.Exec(ctx, `DELETE FROM auth_login_attempts WHERE username=$1`, name); err != nil {
		return err
	}
	if err := s.newSession(c, uid, "", "", ""); err != nil {
		return err
	}
	return c.NoContent()
}

var usernameRule = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{0,63}$`)

// CreateAdmin makes a local system admin, or resets one: idaten admin <username> <email>, password on stdin.
func CreateAdmin(ctx context.Context, app *core.App, args []string, in io.Reader) error {
	if len(args) > 0 && args[0] == "-first" { // an install runs this at every start: once somebody is admin, it changes nothing
		args = args[1:]
		var have bool
		if err := app.DB.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM users WHERE 'system_admin'=ANY(roles) AND deactivated_at IS NULL)`).Scan(&have); err != nil {
			return err
		}
		if have {
			app.Log.Info("there is an admin already; nothing to do")
			return nil
		}
	}
	if len(args) != 2 {
		return errors.New("usage: idaten admin [-first] <username> <email>, with the password on stdin or in IDATEN_ADMIN_PASSWORD")
	}
	name, email := strings.ToLower(args[0]), strings.ToLower(args[1])
	if !usernameRule.MatchString(name) || name == "all" || name == "here" || name == "channel" {
		return errors.New("the username must start with a letter or digit and use only a-z, 0-9, dot, dash and underscore")
	}
	if a, err := mail.ParseAddress(email); err != nil || a.Address != email {
		return fmt.Errorf("%q is not an email address", email)
	}
	b, err := io.ReadAll(io.LimitReader(in, maxCredential+2))
	if err != nil {
		return err
	}
	password := strings.TrimRight(string(b), "\r\n")
	if utf8.RuneCountInString(password) < minPassword {
		return fmt.Errorf("the password must be at least %d characters", minPassword)
	}
	if len(password) > maxCredential || strings.ContainsAny(password, "\r\n") {
		return errors.New("give one password of at most 1024 bytes on stdin")
	}
	hash, err := encodePassword(password)
	if err != nil {
		return err
	}
	var uid core.ID
	created := false
	err = app.Tx(ctx, func(tx *core.Tx) error {
		if err := tx.LockOrder(ctx); err != nil {
			return err
		}
		var source string
		err := tx.QueryRow(ctx, `SELECT id,auth_source FROM users WHERE username=$1 FOR UPDATE`, name).Scan(&uid, &source)
		if err != nil && !core.IsNoRows(err) {
			return err
		}
		exists := err == nil
		if exists && source != "local" {
			return fmt.Errorf("%s already exists and signs in through %s; choose another username", name, source)
		}
		var taken bool
		if err := tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM users WHERE lower(email)=$1 AND id IS DISTINCT FROM $2)`, email, uidOrNil(uid)).Scan(&taken); err != nil {
			return err
		}
		if taken {
			return fmt.Errorf("another account already uses %s", email)
		}
		if exists {
			_, err = tx.Exec(ctx, `UPDATE users SET email=$2,password_hash=$3,deactivated_at=NULL,is_guest=false,
				roles=CASE WHEN 'system_admin'=ANY(roles) THEN roles ELSE roles||'{system_admin}' END, updated_at=now() WHERE id=$1`, uid, email, hash)
		} else {
			uid, created = core.NewID(), true
			_, err = tx.Exec(ctx, `INSERT INTO users(id,username,email,display_name,auth_source,password_hash,roles) VALUES($1,$2,$3,$2,'local',$4,'{system_admin}')`, uid, name, email, hash)
		}
		if err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `DELETE FROM auth_login_attempts WHERE username=$1`, name); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `DELETE FROM sessions WHERE user_id=$1`, uid); err != nil {
			return err
		}
		if err := revoked(ctx, tx, uid, core.ID{}); err != nil {
			return err
		}
		return emitUser(ctx, tx, uid)
	})
	if err != nil {
		return err
	}
	action := "admin.reset"
	if created {
		action = "admin.create"
	}
	app.Audit(nil, action, "user", uid.String(), map[string]any{"username": name, "by": "command line"}, "success")
	if !app.Cfg.LocalLogin {
		app.Log.Warn("password sign-in is off; set IDATEN_LOCAL_LOGIN=true to use this account")
	}
	return nil
}

func uidOrNil(id core.ID) any {
	if id.IsZero() {
		return nil
	}
	return id
}
