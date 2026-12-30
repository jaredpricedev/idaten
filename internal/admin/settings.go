package admin

import (
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"slices"
	"strings"

	"muster/internal/core"
)

// The settings keys that other packages read with app.Setting: site, banner, classification, retention.

// Site is the "site" setting.
type Site struct {
	Name                   string `json:"name"`
	EditWindowSeconds      int    `json:"editWindowSeconds"` // -1 = no limit
	AllowBurnOnRead        bool   `json:"allowBurnOnRead"`
	TeamCreation           string `json:"teamCreation"` // admins | members
	AllowReceipts          bool   `json:"allowReceipts"`
	PublicChannelCreation  string `json:"publicChannelCreation"`
	PrivateChannelCreation string `json:"privateChannelCreation"`
	ChannelMentionLimit    int    `json:"channelMentionLimit"` // @channel is refused above this many members
}

// Banner is the "banner" setting.
type Banner struct {
	Enabled     bool   `json:"enabled"`
	Text        string `json:"text"`
	Tone        string `json:"tone"`
	Dismissible bool   `json:"dismissible"`
}

// Marking is one classification level.
type Marking struct {
	Key        string `json:"key"`
	Label      string `json:"label"`
	Background string `json:"background"`
	Color      string `json:"color"`
}

// Classification is the "classification" setting.
type Classification struct {
	Enabled  bool      `json:"enabled"`
	System   string    `json:"system"`
	Markings []Marking `json:"markings"`
}

// Retention is the "retention" setting. Nil means keep.
type Retention struct {
	MessageDays      *int `json:"messageDays"`
	FileDays         *int `json:"fileDays"`
	AuditDays        *int `json:"auditDays"`
	PurgeDeletedDays int  `json:"purgeDeletedDays"`
}

// Settings is AdminSettings in the contract.
type Settings struct {
	Site           Site           `json:"site"`
	Banner         Banner         `json:"banner"`
	Classification Classification `json:"classification"`
	Retention      Retention      `json:"retention"`
}

const (
	minAuditDays = 90 // shorter would let an administrator erase their own trail within weeks
	maxDays      = 36500
)

// Defaults is what applies until an administrator saves something else.
func Defaults() Settings {
	return Settings{
		Site:   Site{Name: "Muster", EditWindowSeconds: -1, AllowBurnOnRead: true, AllowReceipts: true, TeamCreation: "admins", PublicChannelCreation: "members", PrivateChannelCreation: "members", ChannelMentionLimit: 250},
		Banner: Banner{Tone: "info", Dismissible: true},
		Classification: Classification{System: "unclassified", Markings: []Marking{
			{"unclassified", "UNCLASSIFIED", "#007a33", "#ffffff"},
			{"cui", "CUI", "#502b85", "#ffffff"},
			{"confidential", "CONFIDENTIAL", "#0033a0", "#ffffff"},
			{"secret", "SECRET", "#c8102e", "#ffffff"},
			{"top-secret", "TOP SECRET", "#ff8c00", "#000000"},
			{"top-secret-sci", "TOP SECRET//SCI", "#fce83a", "#000000"},
			{"tlp-red", "TLP:RED", "#000000", "#ff2b2b"},
			{"tlp-amber-strict", "TLP:AMBER+STRICT", "#000000", "#ffc000"},
			{"tlp-amber", "TLP:AMBER", "#000000", "#ffc000"},
			{"tlp-green", "TLP:GREEN", "#000000", "#33ff00"},
			{"tlp-clear", "TLP:CLEAR", "#000000", "#ffffff"},
		}},
		Retention: Retention{PurgeDeletedDays: 365},
	}
}

// load returns the stored settings over the defaults.
func load(ctx context.Context, app *core.App) (Settings, error) {
	s := Defaults()
	def := s.Classification.Markings
	s.Classification.Markings = nil // decoding over a slice would merge old elements into new ones
	for key, into := range map[string]any{"site": &s.Site, "banner": &s.Banner, "classification": &s.Classification, "retention": &s.Retention} {
		if err := app.Setting(ctx, key, into); err != nil {
			return s, fmt.Errorf("setting %s: %w", key, err)
		}
	}
	if s.Classification.Markings == nil {
		s.Classification.Markings = def
	}
	return s, nil
}

var (
	markingKey = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,31}$`)
	hexColor   = regexp.MustCompile(`^#[0-9a-fA-F]{6}$`)
)

func (s *Settings) validate() error {
	s.Site.Name = strings.TrimSpace(s.Site.Name)
	if n := len([]rune(s.Site.Name)); n < 1 || n > 60 {
		return core.Invalid("site.name", "Give the site a name of 1 to 60 characters.")
	}
	if w := s.Site.EditWindowSeconds; w < -1 || w > 366*86400 {
		return core.Invalid("site.editWindowSeconds", "The edit window is -1 (no limit), 0 (no editing) or a number of seconds up to a year.")
	}
	for field, v := range map[string]string{"site.teamCreation": s.Site.TeamCreation, "site.publicChannelCreation": s.Site.PublicChannelCreation, "site.privateChannelCreation": s.Site.PrivateChannelCreation} {
		if v != "admins" && v != "members" {
			return core.Invalid(field, `Choose "admins" or "members".`)
		}
	}
	if n := s.Site.ChannelMentionLimit; n < 1 || n > 1_000_000 {
		return core.Invalid("site.channelMentionLimit", "The channel mention limit is a number from 1 to 1,000,000.")
	}
	b := &s.Banner
	b.Text = strings.TrimSpace(b.Text)
	if len([]rune(b.Text)) > 500 {
		return core.Invalid("banner.text", "Keep the banner under 500 characters.")
	}
	if b.Tone != "info" && b.Tone != "warning" && b.Tone != "critical" {
		return core.Invalid("banner.tone", "The banner tone is info, warning or critical.")
	}
	if b.Enabled && b.Text == "" {
		return core.Invalid("banner.text", "Write the banner text, or turn the banner off.")
	}
	cl := &s.Classification
	if len(cl.Markings) > 40 {
		return core.Invalid("classification.markings", "Use 40 markings or fewer.")
	}
	seen := map[string]bool{}
	for i := range cl.Markings {
		m := &cl.Markings[i]
		m.Label = strings.TrimSpace(m.Label)
		switch {
		case !markingKey.MatchString(m.Key):
			return core.Invalid("classification.markings", fmt.Sprintf("Marking key %q: use lowercase letters, digits, - or _.", m.Key))
		case seen[m.Key]:
			return core.Invalid("classification.markings", fmt.Sprintf("Marking key %q is used twice.", m.Key))
		case m.Label == "" || len([]rune(m.Label)) > 80:
			return core.Invalid("classification.markings", fmt.Sprintf("Marking %q needs a label of up to 80 characters.", m.Key))
		case !hexColor.MatchString(m.Background) || !hexColor.MatchString(m.Color):
			return core.Invalid("classification.markings", fmt.Sprintf("Marking %q: colors are written like #007a33.", m.Key))
		}
		seen[m.Key] = true
	}
	if cl.Markings == nil {
		cl.Markings = []Marking{}
	}
	if cl.Enabled && !seen[cl.System] {
		return core.Invalid("classification.system", "Choose the system marking from the list of markings.")
	}
	r := s.Retention
	for field, v := range map[string]*int{"retention.messageDays": r.MessageDays, "retention.fileDays": r.FileDays} {
		if v != nil && (*v < 1 || *v > maxDays) {
			return core.Invalid(field, "Use a number of days from 1 to 36500, or leave it empty to keep everything.")
		}
	}
	if r.AuditDays != nil && (*r.AuditDays < minAuditDays || *r.AuditDays > maxDays) {
		return core.Invalid("retention.auditDays", fmt.Sprintf("Keep the audit log at least %d days, or leave it empty to keep it all.", minAuditDays))
	}
	if r.PurgeDeletedDays < 0 || r.PurgeDeletedDays > maxDays {
		return core.Invalid("retention.purgeDeletedDays", "Use a number of days from 0 to 36500.")
	}
	return nil
}

func (s *service) getSettings(c *core.Ctx) error {
	v, err := load(c.Context(), s.app)
	if err != nil {
		return err
	}
	return c.OK(v)
}

// putSettings merges whichever sections are sent, field by field, then validates the result as a whole.
func (s *service) putSettings(c *core.Ctx) error {
	var in map[string]json.RawMessage
	if err := c.Bind(&in); err != nil {
		return err
	}
	ctx := c.Context()
	s.app.DropSettings() // merge onto what is stored now, not onto a cached copy
	cur, err := load(ctx, s.app)
	if err != nil {
		return err
	}
	old := cur.Classification.Markings
	into := map[string]any{"site": &cur.Site, "banner": &cur.Banner, "classification": &cur.Classification, "retention": &cur.Retention}
	var changed []string
	for key, raw := range in {
		dst, ok := into[key]
		if !ok {
			return core.BadRequest("%q is not a settings section. Send site, banner, classification or retention.", key)
		}
		var fields map[string]json.RawMessage
		if key == "classification" && json.Unmarshal(raw, &fields) == nil && fields["markings"] != nil {
			cur.Classification.Markings = nil
		}
		if err := json.Unmarshal(raw, dst); err != nil {
			return core.BadRequest("The %s settings are not valid: %v", key, err)
		}
		changed = append(changed, key)
	}
	if err := cur.validate(); err != nil {
		return err
	}
	if slices.Contains(changed, "classification") {
		if err := s.markingsInUse(ctx, old, cur.Classification.Markings); err != nil {
			return err
		}
	}
	slices.Sort(changed)
	values := map[string]any{"site": cur.Site, "banner": cur.Banner, "classification": cur.Classification, "retention": cur.Retention}
	for _, key := range changed {
		if err := s.app.SaveSetting(ctx, c, key, values[key]); err != nil {
			return err
		}
		s.app.DropSettings()
		s.app.Audit(c, "settings.changed", "setting", key, map[string]any{"value": values[key]}, "")
	}
	return c.OK(cur)
}

// markingsInUse refuses to drop a marking that a channel still carries.
func (s *service) markingsInUse(ctx context.Context, old, now []Marking) error {
	var gone []string
	for _, m := range old {
		if !slices.ContainsFunc(now, func(n Marking) bool { return n.Key == m.Key }) {
			gone = append(gone, m.Key)
		}
	}
	if len(gone) == 0 {
		return nil
	}
	var key string
	var n int
	err := s.app.DB.QueryRow(ctx, `SELECT classification,count(*) FROM channels WHERE classification=ANY($1) GROUP BY 1 LIMIT 1`, gone).Scan(&key, &n)
	if core.IsNoRows(err) {
		return nil
	}
	if err != nil {
		return err
	}
	return core.Conflict("%d channel(s) are marked %q. Change their marking before removing it.", n, key)
}

type publicSettings struct {
	SiteName          string         `json:"siteName"`
	Banner            Banner         `json:"banner"`
	Classification    Classification `json:"classification"`
	LinkPreviews      bool           `json:"linkPreviews"`
	CallsEnabled      bool           `json:"callsEnabled"`
	AIEnabled         bool           `json:"aiEnabled"`
	JiraEnabled       bool           `json:"jiraEnabled"`
	PushPublicKey     string         `json:"pushPublicKey"`
	MaxUploadBytes    int64          `json:"maxUploadBytes"`
	EditWindowSeconds int            `json:"editWindowSeconds"`
	AllowBurnOnRead   bool           `json:"allowBurnOnRead"`
	AllowReceipts     bool           `json:"allowReceipts"`
	TeamCreation      string         `json:"teamCreation"`
	OIDC              struct {
		Enabled      bool   `json:"enabled"`
		Name         string `json:"name"`
		AutoRedirect bool   `json:"autoRedirect"`
	} `json:"oidc"`
	LocalLogin bool   `json:"localLogin"`
	Version    string `json:"version"`
}

// public is what the sign-in page needs. Nothing here is secret.
func (s *service) public(c *core.Ctx) error {
	v, err := load(c.Context(), s.app)
	if err != nil {
		return err
	}
	cfg := s.app.Cfg
	p := publicSettings{
		SiteName: v.Site.Name, Banner: v.Banner, Classification: v.Classification,
		LinkPreviews: cfg.LinkPreviews, CallsEnabled: cfg.Calls.Enabled, AIEnabled: cfg.AI.BaseURL != "", JiraEnabled: cfg.Jira.URL != "",
		PushPublicKey: cfg.Push.VAPIDPublic, MaxUploadBytes: cfg.MaxUploadBytes,
		EditWindowSeconds: v.Site.EditWindowSeconds, AllowBurnOnRead: v.Site.AllowBurnOnRead, AllowReceipts: v.Site.AllowReceipts, TeamCreation: v.Site.TeamCreation,
		LocalLogin: cfg.LocalLogin, Version: core.Version,
	}
	p.OIDC.Enabled, p.OIDC.Name, p.OIDC.AutoRedirect = cfg.OIDC.Issuer != "", cfg.OIDC.Name, cfg.OIDC.AutoRedirect
	return c.OK(p)
}
