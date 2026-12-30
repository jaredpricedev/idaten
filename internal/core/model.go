package core

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"slices"
	"strings"
	"time"
)

// User is the signed-in caller, with permissions already resolved from roles.
type User struct {
	ID          ID                  `json:"id"`
	Username    string              `json:"username"`
	DisplayName string              `json:"displayName"`
	Email       string              `json:"email"`
	Kind        string              `json:"kind"`
	IsGuest     bool                `json:"isGuest"`
	Roles       []string            `json:"roles"`
	Permissions []string            `json:"permissions"`
	Attributes  map[string][]string `json:"-"`
	Timezone    string              `json:"timezone"`
	TermsID     ID                  `json:"-"`
	TokenID     ID                  `json:"-"` // the access token this request came with; zero for a browser session
}

// Can reports whether the user holds a system permission. "*" grants all.
func (u *User) Can(p string) bool {
	return u != nil && (slices.Contains(u.Permissions, "*") || slices.Contains(u.Permissions, p))
}
func (u *User) Name() string {
	if u.DisplayName != "" {
		return u.DisplayName
	}
	return u.Username
}

type Session struct {
	ID        ID
	UserID    ID
	ExpiresAt time.Time
}

// UserSelect loads what scanUser needs; alias the table as u.
const UserSelect = `SELECT u.id,u.username,u.display_name,u.email,u.kind,u.is_guest,u.roles,
 COALESCE((SELECT array_agg(DISTINCT p) FROM roles r, unnest(r.permissions) p WHERE r.name = ANY(u.roles)),'{}'),u.attributes,u.timezone,u.terms_accepted_id FROM users u `

func ScanUser(row interface{ Scan(...any) error }) (*User, error) {
	u := &User{}
	err := row.Scan(&u.ID, &u.Username, &u.DisplayName, &u.Email, &u.Kind, &u.IsGuest, &u.Roles, &u.Permissions, &u.Attributes, &u.Timezone, &u.TermsID)
	return u, err
}
func (a *App) UserByID(ctx context.Context, id ID) (*User, error) {
	return ScanUser(a.DB.QueryRow(ctx, UserSelect+`WHERE u.id=$1`, id))
}

// Message is the wire shape everywhere: REST, socket events, exports. Keep in step with web/src/api/types.ts.
type Message struct {
	ID           ID              `json:"id"`
	Seq          int64           `json:"seq"`
	ChannelID    ID              `json:"channelId"`
	UserID       ID              `json:"userId"`
	RootID       ID              `json:"rootId"`
	Kind         string          `json:"kind"`
	Body         string          `json:"body"`
	Props        json.RawMessage `json:"props"`
	Priority     string          `json:"priority"`
	AckRequested bool            `json:"ackRequested"`
	Persistent   bool            `json:"persistent"`
	BurnSeconds  *int            `json:"burnSeconds"`
	Burned       bool            `json:"burned"` // body withheld until the reader reveals it
	ExpiresAt    *time.Time      `json:"expiresAt"`
	ClientID     *string         `json:"clientId"`
	PinnedAt     *time.Time      `json:"pinnedAt"`
	ReplyCount   int             `json:"replyCount"`
	LastReplyAt  *time.Time      `json:"lastReplyAt"`
	Repliers     []ID            `json:"repliers"` // up to 4 most recent
	EditedAt     *time.Time      `json:"editedAt"`
	DeletedAt    *time.Time      `json:"deletedAt"`
	CreatedAt    time.Time       `json:"createdAt"`
	Files        []File          `json:"files"`
	Reactions    []Reaction      `json:"reactions"`
	Acks         []Ack           `json:"acks"`
	Saved        bool            `json:"saved"` // per viewer; always false in socket events
}
type Reaction struct {
	Emoji   string `json:"emoji"`
	UserIDs []ID   `json:"userIds"`
}
type Ack struct {
	UserID ID        `json:"userId"`
	At     time.Time `json:"at"`
}
type File struct {
	ID       ID     `json:"id"`
	Name     string `json:"name"`
	Mime     string `json:"mime"`
	Size     int64  `json:"size"`
	Width    *int   `json:"width"`
	Height   *int   `json:"height"`
	HasThumb bool   `json:"hasThumb"`
}

// Redacted is safe to broadcast: a burn-on-read body and its files are withheld.
func (m Message) Redacted() Message {
	m.Saved = false
	if m.BurnSeconds != nil {
		m.Body, m.Files, m.Burned, m.Props = "", nil, true, json.RawMessage("{}")
	}
	return m
}

type PostInput struct {
	ChannelID, RootID        ID
	Kind                     string // default "user"
	Body                     string
	Props                    map[string]any
	FileIDs                  []ID
	Priority                 string
	AckRequested, Persistent bool
	BurnSeconds              *int
	ClientID                 string
	Silent                   bool // no mentions, no notifications (system messages, imports)
	Broadcast                bool // a reply also shown in the channel
	SkipAccess               bool // the caller has already checked access (webhooks, runs, system messages)
}

// Messages is how other features post and change messages. It does validation, mentions, unread counts, events and notifications.
type Messages interface {
	Post(ctx context.Context, author *User, in PostInput) (*Message, error)
	UpdateProps(ctx context.Context, id ID, props map[string]any) error // merges keys, broadcasts message.updated
	Get(ctx context.Context, viewer *User, id ID) (*Message, error)     // access-checked
}

// TxMessages is the part of the chat package that joins a caller's transaction, for changes that must land together
// with rows of the caller's own. App.Messages implements it.
type TxMessages interface {
	UpdatePropsTx(ctx context.Context, tx *Tx, id ID, props map[string]any) error
	// Address puts a message on a person's Catch up and queues a notification saying why: "oncall" or "handover".
	Address(ctx context.Context, tx *Tx, msg, user ID, why string) error
	// Unaddress takes it off again and drops the notification if it has not gone yet.
	Unaddress(ctx context.Context, tx *Tx, msg, user ID) error
}

// Blobs stores file bytes.
type Blobs interface {
	Put(ctx context.Context, key string, r io.Reader, size int64, mime string) error
	Get(ctx context.Context, key string, rangeHeader string) (body io.ReadCloser, h http.Header, status int, err error)
	Delete(ctx context.Context, key string) error
	Check(ctx context.Context) error
}

// ───────── settings (admin-editable, shared by all pods)

func (a *App) Setting(ctx context.Context, key string, into any) error {
	return a.settings.get(ctx, a, key, into)
}
func (a *App) SaveSetting(ctx context.Context, c *Ctx, key string, v any) error {
	return a.Tx(ctx, func(tx *Tx) error {
		var by ID
		if c != nil && c.User != nil {
			by = c.User.ID
		}
		if _, err := tx.Exec(ctx, `INSERT INTO settings(key,value,updated_by) VALUES($1,$2,$3) ON CONFLICT(key) DO UPDATE SET value=$2,updated_by=$3,updated_at=now()`, key, v, nullID(by)); err != nil {
			return err
		}
		return tx.Emit(ctx, ToAll(), "settings.changed", map[string]string{"key": key})
	})
}

// DropSettings clears the cache; ws calls it on settings.changed.
func (a *App) DropSettings() { a.settings.drop() }

// ───────── audit

// Audit records a security-relevant action. Outcome: success, denied or failure. Never put message bodies or secrets in detail.
func (a *App) Audit(c *Ctx, action, targetType, targetID string, detail map[string]any, outcome string) {
	if detail == nil {
		detail = map[string]any{}
	}
	var uid, sid ID
	name, ip := "", ""
	if c != nil {
		ip = c.IP()
		if c.User != nil {
			uid, name = c.User.ID, c.User.Username
		}
		if c.Session != nil {
			sid = c.Session.ID
		}
	}
	if outcome == "" {
		outcome = "success"
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if _, err := a.DB.Exec(ctx, `INSERT INTO audit_log(actor_id,actor_name,action,target_type,target_id,outcome,ip,session_id,detail) VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9)`, nullID(uid), name, action, targetType, targetID, outcome, ip, nullID(sid), detail); err != nil {
		a.Log.Error("audit write failed", "action", action, "err", err)
		a.Metrics.Inc("idaten_audit_failures_total")
	}
	// Also to stdout, so Alloy or a log forwarder can ship it to a SIEM.
	a.Log.Info("audit", "action", action, "actor", name, "target_type", targetType, "target_id", targetID, "outcome", outcome, "ip", ip, "detail", detail)
}

func Truncate(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return strings.TrimSpace(string(r[:n-1])) + "…"
}

// WithSlices replaces nil slices with empty ones, so they marshal as [] and never null.
func (m Message) WithSlices() Message {
	if m.Repliers == nil {
		m.Repliers = []ID{}
	}
	if m.Files == nil {
		m.Files = []File{}
	}
	if m.Reactions == nil {
		m.Reactions = []Reaction{}
	}
	if m.Acks == nil {
		m.Acks = []Ack{}
	}
	return m
}
