package work

// Boards. A local board keeps its own cards. A Jira board shows what its JQL returns to the person looking, and moving
// a card runs a Jira transition. Access is the team's, or the channel's when the board belongs to one.

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"time"

	"muster/internal/core"

	"github.com/jackc/pgx/v5"
)

type boardColumn struct {
	ID       string   `json:"id"`
	Name     string   `json:"name"`
	Statuses []string `json:"statuses,omitempty"`
	Done     bool     `json:"done,omitempty"`
	Limit    int      `json:"limit,omitempty"`
}
type board struct {
	ID          core.ID       `json:"id"`
	TeamID      core.ID       `json:"teamId"`
	ChannelID   core.ID       `json:"channelId"`
	Name        string        `json:"name"`
	Description string        `json:"description"`
	Kind        string        `json:"kind"`
	JQL         string        `json:"jql"`
	Columns     []boardColumn `json:"columns"`
	ArchivedAt  *time.Time    `json:"archivedAt"`
	OpenCount   int           `json:"openCount"`
	CanEdit     bool          `json:"canEdit"`

	creator core.ID
	admin   bool // may change the board's settings
}

func (b *board) column(id string) *boardColumn {
	for i := range b.Columns {
		if b.Columns[i].ID == id {
			return &b.Columns[i]
		}
	}
	return nil
}

type card struct {
	ID         core.ID    `json:"id"`
	BoardID    core.ID    `json:"boardId"`
	ColumnID   string     `json:"columnId"`
	Position   float64    `json:"position"`
	Title      string     `json:"title"`
	Body       string     `json:"body"`
	AssigneeID core.ID    `json:"assigneeId"`
	DueOn      *string    `json:"dueOn"`
	Labels     []string   `json:"labels"`
	JiraKey    *string    `json:"jiraKey"`
	Jira       *JiraIssue `json:"jira"`
	MessageID  core.ID    `json:"messageId"`
	DoneAt     *time.Time `json:"doneAt"`
	Version    int        `json:"version"`
}

const cardCols = `id,board_id,column_id,position,title,body,assignee_id,due_on::text,labels,jira_key,message_id,done_at,version`

func (k *card) dest() []any {
	return []any{&k.ID, &k.BoardID, &k.ColumnID, &k.Position, &k.Title, &k.Body, &k.AssigneeID, &k.DueOn, &k.Labels, &k.JiraKey, &k.MessageID, &k.DoneAt, &k.Version}
}

// nullable tells a missing JSON field apart from null or "".
type nullable struct {
	Set   bool
	Value string
}

func (n *nullable) UnmarshalJSON(b []byte) error {
	n.Set = true
	var s *string
	if err := json.Unmarshal(b, &s); err != nil {
		return err
	}
	if s != nil {
		n.Value = *s
	}
	return nil
}

func validDate(s string) bool { _, err := time.Parse(time.DateOnly, s); return err == nil }

const maxBoardText = 10_000 // boards are listed whole, so their descriptions stay small

type boards struct{ app *core.App }

func registerBoards(app *core.App) {
	h := &boards{app}
	app.Handle("GET /api/v1/teams/{id}/boards", h.list)
	app.Handle("POST /api/v1/teams/{id}/boards", h.create, core.NoGuests(), core.Rate(30))
	app.Handle("GET /api/v1/boards/{id}", h.get)
	app.Handle("PATCH /api/v1/boards/{id}", h.edit)
	app.Handle("DELETE /api/v1/boards/{id}", h.archive)
	app.Handle("POST /api/v1/boards/{id}/cards", h.addCard, core.Rate(120))
	app.Handle("PATCH /api/v1/cards/{id}", h.editCard)
	app.Handle("POST /api/v1/cards/{id}/move", h.moveCard)
	app.Handle("DELETE /api/v1/cards/{id}", h.deleteCard)
}

const boardCols = `b.id,b.team_id,b.channel_id,b.name,b.description,b.kind,b.jql,b.columns,b.archived_at,b.creator_id,
 (SELECT count(*) FROM cards k WHERE k.board_id=b.id AND k.done_at IS NULL)`

func (b *board) dest() []any {
	return []any{&b.ID, &b.TeamID, &b.ChannelID, &b.Name, &b.Description, &b.Kind, &b.JQL, &b.Columns, &b.ArchivedAt, &b.creator, &b.OpenCount}
}

// access fills in what u may do with b, or refuses without saying whether it exists.
func (h *boards) access(ctx context.Context, u *core.User, b *board) error {
	role, err := h.app.TeamRole(ctx, u, b.TeamID)
	if err != nil {
		return core.NotFound("That board")
	}
	if b.ChannelID.IsZero() {
		if u.IsGuest {
			return core.NotFound("That board")
		}
		b.CanEdit, b.admin = true, role == "admin"
	} else {
		x, err := h.app.CanRead(ctx, u, b.ChannelID)
		if err != nil {
			return core.NotFound("That board")
		}
		b.CanEdit, b.admin = x.Member && x.Channel.ArchivedAt == nil, x.CanManage
	}
	b.admin = b.admin || (b.CanEdit && b.creator == u.ID)
	if b.ArchivedAt != nil {
		b.CanEdit = false
	}
	if b.Kind == "jira" {
		b.OpenCount = 0
		return h.app.DB.QueryRow(ctx, `SELECT count(*) FROM jira_issues i JOIN jira_board_cache c ON i.key=ANY(c.keys) WHERE c.board_id=$1 AND c.viewer=$2 AND i.status_category<>'done'`,
			b.ID, u.ID.String()).Scan(&b.OpenCount)
	}
	return nil
}

func (h *boards) load(ctx context.Context, u *core.User, id core.ID) (*board, error) {
	b := &board{}
	err := h.app.DB.QueryRow(ctx, `SELECT `+boardCols+` FROM boards b WHERE b.id=$1 AND b.archived_at IS NULL`, id).Scan(b.dest()...)
	if core.IsNoRows(err) {
		return nil, core.NotFound("That board")
	}
	if err != nil {
		return nil, err
	}
	return b, h.access(ctx, u, b)
}

func (h *boards) board(c *core.Ctx, write bool) (*board, error) {
	id, err := c.ParamID("id")
	if err != nil {
		return nil, err
	}
	b, err := h.load(c.Context(), c.User, id)
	if err == nil && write && !b.CanEdit {
		err = core.Forbidden("Join the board's channel to change it.")
	}
	return b, err
}

func (h *boards) list(c *core.Ctx) error {
	team, err := c.ParamID("id")
	if err != nil {
		return err
	}
	if _, err := h.app.TeamRole(c.Context(), c.User, team); err != nil {
		return err
	}
	rows, err := h.app.DB.Query(c.Context(), `SELECT `+boardCols+` FROM boards b WHERE b.team_id=$1 AND b.archived_at IS NULL ORDER BY lower(b.name),b.id`, team)
	if err != nil {
		return err
	}
	all, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (b board, err error) { err = r.Scan(b.dest()...); return })
	if err != nil {
		return err
	}
	out := []board{}
	for i := range all {
		err := h.access(c.Context(), c.User, &all[i])
		var e *core.Error
		switch {
		case err == nil:
			out = append(out, all[i])
		case !errors.As(err, &e):
			return err
		}
	}
	return jiraItems(c, out)
}

var boardDefaultColumns = []boardColumn{
	{ID: "todo", Name: "To do", Statuses: []string{"To Do", "Open", "Backlog", "Reopened"}},
	{ID: "doing", Name: "In progress", Statuses: []string{"In Progress"}},
	{ID: "done", Name: "Done", Statuses: []string{"Done", "Closed", "Resolved"}, Done: true},
}

func checkColumns(cols []boardColumn, kind string) ([]boardColumn, error) {
	if len(cols) == 0 {
		cols = slices.Clone(boardDefaultColumns)
	}
	if len(cols) > 12 {
		return nil, core.Invalid("columns", "A board can have at most 12 columns.")
	}
	seen := map[string]bool{}
	for i := range cols {
		k := &cols[i]
		k.Name = strings.TrimSpace(k.Name)
		if k.ID == "" {
			k.ID = core.NewID().String()
		}
		if k.Name == "" || len([]rune(k.Name)) > 50 || len(k.ID) > 64 || seen[k.ID] {
			return nil, core.Invalid("columns", "Each column needs its own id and a name of 50 characters or fewer.")
		}
		if k.Limit < 0 || len(k.Statuses) > 30 || slices.ContainsFunc(k.Statuses, func(s string) bool { return len(s) > 200 }) {
			return nil, core.Invalid("columns", "Check the limit and statuses of column "+k.Name+".")
		}
		if kind == "local" {
			k.Statuses = nil
		}
		seen[k.ID] = true
	}
	return cols, nil
}

// checkJQL runs the query once, so a mistake is reported while the person is still editing it.
func (h *boards) checkJQL(ctx context.Context, u *core.User, jql string) error {
	s := jiraFor(h.app)
	if s == nil || s.c.base == "" {
		return errJiraOff
	}
	if strings.TrimSpace(jql) == "" || len(jql) > 4000 {
		return core.Invalid("jql", "Write the JQL that picks this board's issues.")
	}
	a, err := s.own(ctx, u.ID)
	if err != nil {
		return err
	}
	_, err = s.search(ctx, a, jql, 1, []string{"summary"}, false)
	var e *jiraErr
	if errors.As(err, &e) && e.Status == 400 {
		return core.Invalid("jql", "Jira cannot run that search: "+e.text())
	}
	if err != nil {
		return jiraHuman(err)
	}
	return nil
}

func (h *boards) create(c *core.Ctx) error {
	team, err := c.ParamID("id")
	if err != nil {
		return err
	}
	ctx := c.Context()
	if _, err := h.app.TeamRole(ctx, c.User, team); err != nil {
		return err
	}
	var in board
	if err := c.Bind(&in); err != nil {
		return err
	}
	b := &board{ID: core.NewID(), TeamID: team, ChannelID: in.ChannelID, Name: strings.TrimSpace(in.Name), Description: in.Description, Kind: in.Kind, JQL: in.JQL, CanEdit: true, admin: true}
	if b.Kind == "" {
		b.Kind = "local"
	}
	if b.Name == "" || len([]rune(b.Name)) > 100 {
		return core.Invalid("name", "Give the board a name of 100 characters or fewer.")
	}
	if len(b.Description) > maxBoardText {
		return core.Invalid("description", "Keep the description under 10,000 characters.")
	}
	if b.Kind != "local" && b.Kind != "jira" {
		return core.Invalid("kind", "A board is local or jira.")
	}
	if b.Columns, err = checkColumns(in.Columns, b.Kind); err != nil {
		return err
	}
	if !b.ChannelID.IsZero() {
		x, err := h.app.CanPost(ctx, c.User, b.ChannelID)
		if err != nil {
			return err
		}
		if x.Channel.TeamID != team {
			return core.Invalid("channelId", "That channel belongs to another team.")
		}
	}
	if b.Kind == "jira" {
		if err := h.checkJQL(ctx, c.User, b.JQL); err != nil {
			return err
		}
	} else {
		b.JQL = ""
	}
	err = h.app.Tx(ctx, func(tx *core.Tx) error {
		if _, err := tx.Exec(ctx, `INSERT INTO boards(id,team_id,channel_id,name,description,kind,jql,columns,creator_id) VALUES($1,$2,NULLIF($3,'00000000-0000-0000-0000-000000000000'::uuid),$4,$5,$6,$7,$8,$9)`,
			b.ID, team, b.ChannelID, b.Name, b.Description, b.Kind, b.JQL, b.Columns, c.User.ID); err != nil {
			return err
		}
		return h.changed(ctx, tx, b)
	})
	if err != nil {
		return err
	}
	return c.JSON(201, b)
}

func (h *boards) audience(b *board) core.Audience {
	if !b.ChannelID.IsZero() {
		return core.ToChannel(b.ChannelID)
	}
	return core.ToTeam(b.TeamID)
}
func (h *boards) changed(ctx context.Context, tx *core.Tx, b *board) error {
	return tx.Emit(ctx, h.audience(b), "board.changed", map[string]any{"boardId": b.ID})
}

// cardEvent sends the card itself where everyone who receives it may see it, and otherwise only says the board changed.
// Guests are in the team but may not read team boards. Jira details are never in events.
func (h *boards) cardEvent(ctx context.Context, tx *core.Tx, b *board, k *card) error {
	if b.ChannelID.IsZero() {
		var guests bool
		if err := tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM team_members m JOIN users u ON u.id=m.user_id WHERE m.team_id=$1 AND u.is_guest)`, b.TeamID).Scan(&guests); err != nil {
			return err
		}
		if guests {
			return h.changed(ctx, tx, b)
		}
	}
	e := *k
	e.Jira = nil
	return tx.Emit(ctx, h.audience(b), "card.changed", map[string]any{"card": e})
}

func (h *boards) edit(c *core.Ctx) error {
	b, err := h.board(c, true)
	if err != nil {
		return err
	}
	var in struct {
		Name        *string        `json:"name"`
		Description *string        `json:"description"`
		JQL         *string        `json:"jql"`
		Columns     *[]boardColumn `json:"columns"`
		ChannelID   nullable       `json:"channelId"`
	}
	if err := c.Bind(&in); err != nil {
		return err
	}
	ctx := c.Context()
	before := *b
	if in.Name != nil {
		if b.Name = strings.TrimSpace(*in.Name); b.Name == "" || len([]rune(b.Name)) > 100 {
			return core.Invalid("name", "Give the board a name of 100 characters or fewer.")
		}
	}
	if in.Description != nil {
		if len(*in.Description) > maxBoardText {
			return core.Invalid("description", "Keep the description under 10,000 characters.")
		}
		b.Description = *in.Description
	}
	if in.Columns != nil {
		if b.Columns, err = checkColumns(*in.Columns, b.Kind); err != nil {
			return err
		}
	}
	jqlChanged := in.JQL != nil && b.Kind == "jira" && *in.JQL != b.JQL
	if jqlChanged {
		b.JQL = *in.JQL
		if err := h.checkJQL(ctx, c.User, b.JQL); err != nil {
			return err
		}
	}
	if in.ChannelID.Set {
		var ch core.ID
		if in.ChannelID.Value != "" {
			if ch, err = core.ParseID(in.ChannelID.Value); err != nil {
				return core.Invalid("channelId", "Choose a channel.")
			}
		}
		if ch != b.ChannelID {
			// Moving a board changes who can read it, so it takes more than being able to edit cards.
			if !b.admin {
				return core.Forbidden("Only the board's creator or an admin can move it to another channel.")
			}
			if !ch.IsZero() {
				x, err := h.app.CanPost(ctx, c.User, ch)
				if err != nil {
					return err
				}
				if x.Channel.TeamID != b.TeamID {
					return core.Invalid("channelId", "That channel belongs to another team.")
				}
			}
			b.ChannelID = ch
			h.app.Audit(c, "board.move", "board", b.ID.String(), map[string]any{"from": before.ChannelID, "to": ch}, "success")
		}
	}
	err = h.app.Tx(ctx, func(tx *core.Tx) error {
		if _, err := tx.Exec(ctx, `SELECT 1 FROM boards WHERE id=$1 FOR UPDATE`, b.ID); err != nil {
			return err
		}
		if b.Kind == "local" {
			ids := make([]string, len(b.Columns))
			for i, k := range b.Columns {
				ids[i] = k.ID
			}
			var lost int
			if err := tx.QueryRow(ctx, `SELECT count(*) FROM cards WHERE board_id=$1 AND NOT column_id=ANY($2)`, b.ID, ids).Scan(&lost); err != nil {
				return err
			}
			if lost > 0 {
				return core.Conflict("Move the %d cards out of the column before removing it.", lost)
			}
			for _, k := range b.Columns {
				if _, err := tx.Exec(ctx, `UPDATE cards SET done_at=CASE WHEN $3 THEN COALESCE(done_at,now()) END WHERE board_id=$1 AND column_id=$2`, b.ID, k.ID, k.Done); err != nil {
					return err
				}
			}
		}
		if jqlChanged {
			if _, err := tx.Exec(ctx, `DELETE FROM jira_board_cache WHERE board_id=$1`, b.ID); err != nil {
				return err
			}
		}
		if _, err := tx.Exec(ctx, `UPDATE boards SET name=$2,description=$3,jql=$4,columns=$5,channel_id=NULLIF($6,'00000000-0000-0000-0000-000000000000'::uuid) WHERE id=$1`,
			b.ID, b.Name, b.Description, b.JQL, b.Columns, b.ChannelID); err != nil {
			return err
		}
		if before.ChannelID != b.ChannelID {
			if err := h.changed(ctx, tx, &before); err != nil {
				return err
			}
		}
		return h.changed(ctx, tx, b)
	})
	if err != nil {
		return err
	}
	return c.OK(b)
}

func (h *boards) archive(c *core.Ctx) error {
	b, err := h.board(c, false)
	if err != nil {
		return err
	}
	if !b.admin {
		return core.Forbidden("Only the board's creator or an admin can archive it.")
	}
	ctx := c.Context()
	if err := h.app.Tx(ctx, func(tx *core.Tx) error {
		if _, err := tx.Exec(ctx, `UPDATE boards SET archived_at=now() WHERE id=$1`, b.ID); err != nil {
			return err
		}
		return h.changed(ctx, tx, b)
	}); err != nil {
		return err
	}
	h.app.Audit(c, "board.archive", "board", b.ID.String(), nil, "success")
	return c.NoContent()
}

func (h *boards) cards(ctx context.Context, id core.ID) ([]card, error) {
	rows, err := h.app.DB.Query(ctx, `SELECT `+cardCols+` FROM cards WHERE board_id=$1 ORDER BY column_id,position,id LIMIT 2000`, id)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(r pgx.CollectableRow) (k card, err error) { err = r.Scan(k.dest()...); return })
}

// decorate adds the Jira issue to local cards that name one, as far as this person may see it.
func (h *boards) decorate(ctx context.Context, u *core.User, cards []card) {
	s := jiraFor(h.app)
	if s == nil || s.c.base == "" {
		return
	}
	var keys []string
	for _, k := range cards {
		if k.JiraKey != nil && !slices.Contains(keys, *k.JiraKey) {
			keys = append(keys, *k.JiraKey)
		}
	}
	if len(keys) == 0 {
		return
	}
	a, err := s.reader(ctx, u)
	if err != nil {
		return
	}
	got := map[string]JiraIssue{}
	for chunk := range slices.Chunk(keys, 100) {
		issues, err := s.cards(ctx, a, chunk)
		if err != nil {
			h.app.Log.Warn("jira: board cards", "err", err)
			return
		}
		for _, i := range issues {
			got[i.Key] = i
		}
	}
	for n := range cards {
		if k := cards[n].JiraKey; k != nil {
			if i, ok := got[*k]; ok {
				cards[n].Jira = &i
			}
		}
	}
}

func (h *boards) get(c *core.Ctx) error {
	b, err := h.board(c, false)
	if err != nil {
		return err
	}
	var cards []card
	if b.Kind == "jira" {
		if cards, err = h.jiraCards(c.Context(), c.User, b); err != nil {
			return err
		}
	} else {
		if cards, err = h.cards(c.Context(), b.ID); err != nil {
			return err
		}
		h.decorate(c.Context(), c.User, cards)
	}
	return c.OK(map[string]any{"board": b, "cards": append([]card{}, cards...)})
}

// ───────── cards

type cardInput struct {
	ColumnID   *string   `json:"columnId"`
	Position   *float64  `json:"position"`
	Title      *string   `json:"title"`
	Body       *string   `json:"body"`
	AssigneeID nullable  `json:"assigneeId"`
	DueOn      nullable  `json:"dueOn"`
	Labels     *[]string `json:"labels"`
	JiraKey    nullable  `json:"jiraKey"`
	MessageID  core.ID   `json:"messageId"`
	Version    int       `json:"version"`
}

// apply validates the changes and puts them on k. The column and position are the caller's job.
func (h *boards) apply(ctx context.Context, u *core.User, b *board, k *card, in *cardInput) error {
	if in.Title != nil {
		k.Title = strings.TrimSpace(*in.Title)
	}
	if in.Body != nil {
		k.Body = *in.Body
	}
	if in.AssigneeID.Set {
		k.AssigneeID = core.ID{}
		if in.AssigneeID.Value != "" {
			id, err := core.ParseID(in.AssigneeID.Value)
			var member bool
			if err == nil {
				err = h.app.DB.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM team_members WHERE team_id=$1 AND user_id=$2)`, b.TeamID, id).Scan(&member)
			}
			if err != nil || !member {
				return core.Invalid("assigneeId", "Assign the card to someone in this team.")
			}
			k.AssigneeID = id
		}
	}
	if in.DueOn.Set {
		k.DueOn = nil
		if v := in.DueOn.Value; v != "" {
			if !validDate(v) {
				return core.Invalid("dueOn", "Use a date such as 2026-03-31.")
			}
			k.DueOn = &v
		}
	}
	if in.Labels != nil {
		k.Labels = []string{}
		for _, l := range *in.Labels {
			if l = strings.TrimSpace(l); l != "" && !slices.Contains(k.Labels, l) {
				k.Labels = append(k.Labels, core.Truncate(l, 50))
			}
		}
		if len(k.Labels) > 20 {
			return core.Invalid("labels", "A card can have at most 20 labels.")
		}
	}
	if in.JiraKey.Set {
		k.JiraKey = nil
		if in.JiraKey.Value != "" {
			key, err := jiraKey(in.JiraKey.Value)
			if err != nil {
				return core.Invalid("jiraKey", "Use an issue key such as PLAT-12.")
			}
			k.JiraKey = &key
		}
	}
	if k.Title == "" && k.JiraKey != nil {
		k.Title = *k.JiraKey // never the issue's summary: the card is visible to people Jira may not allow
	}
	if k.Title == "" || len([]rune(k.Title)) > 300 {
		return core.Invalid("title", "Give the card a title of 300 characters or fewer.")
	}
	if len(k.Body) > 100_000 {
		return core.Invalid("body", "That description is too long for a card.")
	}
	return nil
}

// place puts k in a column inside tx, enforcing the column's limit. The board row must be locked.
func (h *boards) place(ctx context.Context, tx *core.Tx, b *board, k *card, column string, position *float64) error {
	col := b.column(column)
	if col == nil {
		return core.Invalid("columnId", "That column is not on this board.")
	}
	if col.Limit > 0 && column != k.ColumnID {
		var n int
		if err := tx.QueryRow(ctx, `SELECT count(*) FROM cards WHERE board_id=$1 AND column_id=$2 AND id<>$3`, b.ID, column, k.ID).Scan(&n); err != nil {
			return err
		}
		if n >= col.Limit {
			return core.Conflict("%s is at its limit of %d. Finish or move a card out of it first.", col.Name, col.Limit)
		}
	}
	switch {
	case position != nil:
		k.Position = *position
	case column != k.ColumnID:
		if err := tx.QueryRow(ctx, `SELECT COALESCE(max(position),0)+1000 FROM cards WHERE board_id=$1 AND column_id=$2 AND id<>$3`, b.ID, column, k.ID).Scan(&k.Position); err != nil {
			return err
		}
	}
	k.ColumnID = column
	switch {
	case !col.Done:
		k.DoneAt = nil
	case k.DoneAt == nil:
		now := time.Now().UTC()
		k.DoneAt = &now
	}
	return nil
}

// rebalance spreads a column out again once two cards have come too close to fit another between them.
func (h *boards) rebalance(ctx context.Context, tx *core.Tx, b *board, k *card) error {
	var crowded bool
	if err := tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM cards WHERE board_id=$1 AND column_id=$2 AND id<>$3 AND abs(position-$4)<0.000001)`, b.ID, k.ColumnID, k.ID, k.Position).Scan(&crowded); err != nil || !crowded {
		return err
	}
	// The card that just moved goes before the one it landed on.
	if _, err := tx.Exec(ctx, `UPDATE cards c SET position=r.n*1000 FROM (SELECT id,row_number() OVER (ORDER BY position,(id<>$3),id) n FROM cards WHERE board_id=$1 AND column_id=$2) r WHERE c.id=r.id`, b.ID, k.ColumnID, k.ID); err != nil {
		return err
	}
	if err := tx.QueryRow(ctx, `SELECT position FROM cards WHERE id=$1`, k.ID).Scan(&k.Position); err != nil {
		return err
	}
	return h.changed(ctx, tx, b)
}

func (h *boards) save(ctx context.Context, tx *core.Tx, k *card) error {
	return tx.QueryRow(ctx, `UPDATE cards SET column_id=$2,position=$3,title=$4,body=$5,assignee_id=NULLIF($6,'00000000-0000-0000-0000-000000000000'::uuid),due_on=$7::text::date,
		labels=$8,jira_key=$9,done_at=$10,version=version+1,updated_at=now() WHERE id=$1 RETURNING version`,
		k.ID, k.ColumnID, k.Position, k.Title, k.Body, k.AssigneeID, k.DueOn, k.Labels, k.JiraKey, k.DoneAt).Scan(&k.Version)
}

func (h *boards) addCard(c *core.Ctx) error {
	b, err := h.board(c, true)
	if err != nil {
		return err
	}
	if b.Kind == "jira" {
		return core.BadRequest("This board shows Jira issues. Create the issue in Jira; it appears here when the board's search matches it.")
	}
	var in cardInput
	if err := c.Bind(&in); err != nil {
		return err
	}
	ctx := c.Context()
	k := &card{ID: core.NewID(), BoardID: b.ID, Labels: []string{}, Version: 1}
	if err := h.apply(ctx, c.User, b, k, &in); err != nil {
		return err
	}
	if !in.MessageID.IsZero() {
		if _, err := h.app.Messages.Get(ctx, c.User, in.MessageID); err != nil {
			return err
		}
		k.MessageID = in.MessageID
	}
	column := b.Columns[0].ID
	if in.ColumnID != nil && *in.ColumnID != "" {
		column = *in.ColumnID
	}
	err = h.app.Tx(ctx, func(tx *core.Tx) error {
		if _, err := tx.Exec(ctx, `SELECT 1 FROM boards WHERE id=$1 FOR UPDATE`, b.ID); err != nil {
			return err
		}
		if err := h.place(ctx, tx, b, k, column, in.Position); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `INSERT INTO cards(id,board_id,column_id,position,title,message_id,creator_id) VALUES($1,$2,$3,$4,$5,NULLIF($6,'00000000-0000-0000-0000-000000000000'::uuid),$7)`,
			k.ID, b.ID, k.ColumnID, k.Position, k.Title, k.MessageID, c.User.ID); err != nil {
			return err
		}
		if err := h.save(ctx, tx, k); err != nil {
			return err
		}
		if err := h.rebalance(ctx, tx, b, k); err != nil {
			return err
		}
		return h.cardEvent(ctx, tx, b, k)
	})
	if err != nil {
		return err
	}
	one := []card{*k}
	h.decorate(ctx, c.User, one)
	return c.JSON(201, one[0])
}

// card loads a card and its board and checks that this person may change it.
func (h *boards) card(c *core.Ctx) (*board, *card, error) {
	id, err := c.ParamID("id")
	if err != nil {
		return nil, nil, err
	}
	k := &card{}
	err = h.app.DB.QueryRow(c.Context(), `SELECT `+cardCols+` FROM cards WHERE id=$1`, id).Scan(k.dest()...)
	if core.IsNoRows(err) {
		return nil, nil, core.NotFound("That card")
	}
	if err != nil {
		return nil, nil, err
	}
	b, err := h.load(c.Context(), c.User, k.BoardID)
	if err != nil {
		return nil, nil, core.NotFound("That card")
	}
	if !b.CanEdit {
		return nil, nil, core.Forbidden("Join the board's channel to change its cards.")
	}
	return b, k, nil
}

// update locks the board, reads the card again and applies change to it.
func (h *boards) update(ctx context.Context, b *board, id core.ID, change func(*core.Tx, *card) error) (*card, error) {
	k := &card{}
	err := h.app.Tx(ctx, func(tx *core.Tx) error {
		if _, err := tx.Exec(ctx, `SELECT 1 FROM boards WHERE id=$1 FOR UPDATE`, b.ID); err != nil {
			return err
		}
		err := tx.QueryRow(ctx, `SELECT `+cardCols+` FROM cards WHERE id=$1 FOR UPDATE`, id).Scan(k.dest()...)
		if core.IsNoRows(err) {
			return core.NotFound("That card")
		}
		if err != nil {
			return err
		}
		if err := change(tx, k); err != nil {
			return err
		}
		if err := h.save(ctx, tx, k); err != nil {
			return err
		}
		if err := h.rebalance(ctx, tx, b, k); err != nil {
			return err
		}
		return h.cardEvent(ctx, tx, b, k)
	})
	return k, err
}

func (h *boards) editCard(c *core.Ctx) error {
	b, k, err := h.card(c)
	if err != nil {
		return err
	}
	if b.Kind == "jira" {
		return core.BadRequest("This card is a Jira issue. Change the issue itself.")
	}
	var in cardInput
	if err := c.Bind(&in); err != nil {
		return err
	}
	ctx := c.Context()
	// Validate before the lock, against a copy; the version check makes sure the copy was current.
	draft := *k
	if err := h.apply(ctx, c.User, b, &draft, &in); err != nil {
		return err
	}
	out, err := h.update(ctx, b, k.ID, func(tx *core.Tx, cur *card) error {
		if in.Version != cur.Version {
			return core.Conflict("Someone else changed this card. Reload it and make your change again.")
		}
		column := cur.ColumnID
		if in.ColumnID != nil {
			column = *in.ColumnID
		}
		cur.Title, cur.Body, cur.AssigneeID, cur.DueOn, cur.Labels, cur.JiraKey = draft.Title, draft.Body, draft.AssigneeID, draft.DueOn, draft.Labels, draft.JiraKey
		if in.ColumnID == nil && in.Position == nil {
			return nil
		}
		return h.place(ctx, tx, b, cur, column, in.Position)
	})
	if err != nil {
		return err
	}
	one := []card{*out}
	h.decorate(ctx, c.User, one)
	return c.OK(one[0])
}

func (h *boards) moveCard(c *core.Ctx) error {
	b, k, err := h.card(c)
	if err != nil {
		return err
	}
	var in cardInput
	if err := c.Bind(&in); err != nil {
		return err
	}
	if in.ColumnID == nil {
		return core.Invalid("columnId", "Say which column to move the card to.")
	}
	if b.Kind == "jira" {
		return h.moveIssue(c, b, k, *in.ColumnID)
	}
	ctx := c.Context()
	out, err := h.update(ctx, b, k.ID, func(tx *core.Tx, cur *card) error { return h.place(ctx, tx, b, cur, *in.ColumnID, in.Position) })
	if err != nil {
		return err
	}
	one := []card{*out}
	h.decorate(ctx, c.User, one)
	return c.OK(one[0])
}

func (h *boards) deleteCard(c *core.Ctx) error {
	b, k, err := h.card(c)
	if err != nil {
		return err
	}
	if b.Kind == "jira" {
		return core.BadRequest("This card is a Jira issue. It leaves the board when the board's search no longer matches it.")
	}
	ctx := c.Context()
	if err := h.app.Tx(ctx, func(tx *core.Tx) error {
		tag, err := tx.Exec(ctx, `DELETE FROM cards WHERE id=$1`, k.ID)
		if err != nil || tag.RowsAffected() == 0 {
			return err
		}
		return tx.Emit(ctx, h.audience(b), "card.deleted", map[string]any{"id": k.ID, "boardId": b.ID})
	}); err != nil {
		return err
	}
	return c.NoContent()
}
