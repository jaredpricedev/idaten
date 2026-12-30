package notify

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"html"
	"mime"
	"mime/multipart"
	"mime/quotedprintable"
	"net"
	"net/mail"
	"net/smtp"
	"net/textproto"
	"os"
	"strconv"
	"strings"
	"time"

	"idaten/internal/core"

	"github.com/jackc/pgx/v5"
)

// item is one message as an email describes it. Excerpt and names are empty when they may not leave the server.
type item struct {
	Where, Who, Excerpt, Link string
	At                        time.Time
}

func (s *service) itemFor(f *facts, loc *time.Location) item {
	it := item{Link: s.link(f.message), At: f.at.In(loc), Where: "a marked channel"}
	if f.classification != "" {
		return it
	}
	it.Who = f.author
	it.Where = "a direct message"
	if f.channelKind == "public" || f.channelKind == "private" {
		it.Where = "~" + f.channelName
	}
	if !s.app.Cfg.Push.IDOnly && !f.burn {
		it.Excerpt = core.Truncate(f.text, 300)
	}
	return it
}

func (s *service) link(message core.ID) string {
	return s.app.Cfg.PublicURL.String() + "/m/" + message.String()
}

// compose builds a multipart message with a plain and an HTML part and no remote content.
func (s *service) compose(to, subject string, items []item, now time.Time) ([]byte, error) {
	from := s.app.Cfg.SMTP.From
	if _, err := mail.ParseAddress(from); err != nil {
		return nil, fmt.Errorf("IDATEN_SMTP_FROM is not an email address: %w", err)
	}
	clean := strings.NewReplacer("\r", " ", "\n", " ").Replace
	settings := s.app.Cfg.PublicURL.String() + "/settings/notifications"
	var text, rich strings.Builder
	rich.WriteString(`<!doctype html><html><body style="font-family:sans-serif;color:#1c1c1c">`)
	for _, it := range items {
		head := "New message in " + it.Where
		if it.Who != "" {
			head = it.Who + " in " + it.Where
		}
		head += ", " + it.At.Format("Mon 2 Jan 15:04 MST")
		fmt.Fprintf(&text, "%s\n", head)
		fmt.Fprintf(&rich, `<p><strong>%s</strong><br>`, html.EscapeString(head))
		if it.Excerpt != "" {
			fmt.Fprintf(&text, "  %s\n", strings.ReplaceAll(it.Excerpt, "\n", "\n  "))
			fmt.Fprintf(&rich, `<span style="white-space:pre-wrap">%s</span><br>`, html.EscapeString(it.Excerpt))
		}
		fmt.Fprintf(&text, "%s\n\n", it.Link)
		fmt.Fprintf(&rich, `<a href="%s">Open in Idaten</a></p>`, html.EscapeString(it.Link))
	}
	fmt.Fprintf(&text, "Change which emails you get: %s\n", settings)
	fmt.Fprintf(&rich, `<p style="color:#666;font-size:12px"><a href="%s">Change which emails you get</a></p></body></html>`, html.EscapeString(settings))

	var body bytes.Buffer
	w := multipart.NewWriter(&body)
	for _, p := range [][2]string{{"text/plain", text.String()}, {"text/html", rich.String()}} {
		part, err := w.CreatePart(textproto.MIMEHeader{"Content-Type": {p[0] + "; charset=utf-8"}, "Content-Transfer-Encoding": {"quoted-printable"}})
		if err != nil {
			return nil, err
		}
		q := quotedprintable.NewWriter(part)
		q.Write([]byte(p[1]))
		q.Close()
	}
	w.Close()
	var out bytes.Buffer
	for _, h := range [][2]string{
		{"From", clean(from)}, {"To", clean(to)}, {"Subject", mime.QEncoding.Encode("utf-8", clean(subject))},
		{"Date", now.Format(time.RFC1123Z)}, {"Message-ID", "<" + core.NewID().String() + "@" + s.app.Cfg.PublicURL.Hostname() + ">"},
		{"List-Unsubscribe", "<" + settings + ">"}, {"Auto-Submitted", "auto-generated"},
		{"MIME-Version", "1.0"}, {"Content-Type", `multipart/alternative; boundary="` + w.Boundary() + `"`},
	} {
		fmt.Fprintf(&out, "%s: %s\r\n", h[0], h[1])
	}
	out.WriteString("\r\n")
	out.Write(body.Bytes())
	return out.Bytes(), nil
}

func (s *service) sendMail(ctx context.Context, to string, msg []byte) error {
	cfg := s.app.Cfg.SMTP
	tc := &tls.Config{ServerName: cfg.Host, MinVersion: tls.VersionTLS12}
	if cfg.CAFile != "" {
		pool, err := x509.SystemCertPool()
		if err != nil {
			pool = x509.NewCertPool()
		}
		pem, err := os.ReadFile(cfg.CAFile)
		if err != nil {
			return err
		}
		if !pool.AppendCertsFromPEM(pem) {
			return errors.New("IDATEN_SMTP_CA_FILE holds no usable certificates")
		}
		tc.RootCAs = pool
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	conn, err := (&net.Dialer{}).DialContext(ctx, "tcp", net.JoinHostPort(cfg.Host, strconv.Itoa(cfg.Port)))
	if err != nil {
		return err
	}
	defer conn.Close()
	deadline, _ := ctx.Deadline()
	conn.SetDeadline(deadline)
	if cfg.TLS == "tls" {
		conn = tls.Client(conn, tc)
	}
	c, err := smtp.NewClient(conn, cfg.Host)
	if err != nil {
		return err
	}
	switch cfg.TLS {
	case "tls", "none":
	default: // STARTTLS, and never fall back to clear text
		if err := c.StartTLS(tc); err != nil {
			return fmt.Errorf("STARTTLS: %w", err)
		}
	}
	if cfg.Username != "" {
		if err := c.Auth(smtp.PlainAuth("", cfg.Username, cfg.Password, cfg.Host)); err != nil {
			return err
		}
	}
	from, err := mail.ParseAddress(cfg.From)
	if err != nil {
		return err
	}
	if err := c.Mail(from.Address); err != nil {
		return err
	}
	if err := c.Rcpt(to); err != nil {
		return err
	}
	w, err := c.Data()
	if err != nil {
		return err
	}
	if _, err := w.Write(msg); err != nil {
		return err
	}
	if err := w.Close(); err != nil {
		return err
	}
	c.Quit()
	return nil
}

func (s *service) mailConfigured() bool {
	return s.app.Cfg.SMTP.Host != "" && s.app.Cfg.SMTP.From != ""
}

// digests sends each person at most one email an hour with everything still unread. A message waits 15 minutes
// first, so someone who is about to read it is not mailed.
func (s *service) digests(ctx context.Context) error {
	if !s.mailConfigured() {
		return nil
	}
	rows, err := s.app.DB.Query(ctx, `SELECT user_id FROM email_digest p WHERE sent_at IS NULL GROUP BY user_id
		HAVING min(queued_at) <= now() - interval '15 minutes'
		AND NOT EXISTS(SELECT 1 FROM email_digest d WHERE d.user_id=p.user_id AND d.sent_at > now() - interval '1 hour')`)
	if err != nil {
		return err
	}
	users, err := pgx.CollectRows(rows, pgx.RowTo[core.ID])
	if err != nil {
		return err
	}
	var failed []error
	for _, u := range users {
		if err := s.digest(ctx, u); err != nil {
			failed = append(failed, err)
		}
	}
	return errors.Join(failed...)
}

func (s *service) digest(ctx context.Context, user core.ID) error {
	rows, err := s.app.DB.Query(ctx, `SELECT message_id FROM email_digest WHERE user_id=$1 AND sent_at IS NULL ORDER BY id LIMIT 50`, user)
	if err != nil {
		return err
	}
	ids, err := pgx.CollectRows(rows, pgx.RowTo[core.ID])
	if err != nil {
		return err
	}
	var items []item
	var email string
	var keep, drop []core.ID
	for _, id := range ids {
		f, err := s.facts(ctx, user, id)
		if err != nil {
			return err
		}
		if f == nil || f.read || !f.canRead || f.deactivated {
			drop = append(drop, id)
			continue
		}
		if f.dnd(time.Now()) {
			return nil // wait until they are back
		}
		if _, quiet := f.quiet(time.Now()); quiet {
			return nil
		}
		email = f.email
		items = append(items, s.itemFor(f, f.location()))
		keep = append(keep, id)
	}
	if _, err := s.app.DB.Exec(ctx, `DELETE FROM email_digest WHERE user_id=$1 AND message_id=ANY($2)`, user, drop); err != nil || len(items) == 0 {
		return err
	}
	subject := "1 unread message for you"
	if len(items) > 1 {
		subject = strconv.Itoa(len(items)) + " unread messages for you"
	}
	msg, err := s.compose(email, subject, items, time.Now())
	if err != nil {
		return err
	}
	if err := s.sendMail(ctx, email, msg); err != nil {
		s.record(ctx, user, keep[0], "email", "Email digest failed; it will be tried again: "+core.Truncate(err.Error(), 150))
		return err
	}
	if _, err := s.app.DB.Exec(ctx, `UPDATE email_digest SET sent_at=now() WHERE user_id=$1 AND message_id=ANY($2)`, user, keep); err != nil {
		return err
	}
	s.record(ctx, user, keep[len(keep)-1], "email", fmt.Sprintf("Emailed %s a digest of %d", email, len(items)))
	return nil
}
