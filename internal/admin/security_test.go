package admin

import (
	"testing"

	"muster/internal/core"
)

// compliance.manage runs holds; reading other people's words is a permission of its own.
func TestReadingMessagesNeedsItsOwnPermission(t *testing.T) {
	e := setup(t)
	e.Exec(`INSERT INTO roles(name,display_name,permissions) VALUES('holds','Holds','{compliance.manage}')`)
	clerk, officer := e.User("clerk", "holds"), e.User("officer", "compliance_officer")
	ch := e.Channel(e.Team("t", officer), "private", "p", officer)
	e.msg(ch, officer, "private words", 0, core.ID{})
	for _, r := range [][2]string{{"GET", "/admin/review/channels/" + ch.String() + "/messages"}, {"POST", "/admin/exports"}, {"GET", "/admin/exports/" + core.NewID().String() + "/download"}} {
		if got := e.Do(clerk, r[0], r[1], map[string]any{"name": "x"}, nil); got != 403 {
			t.Errorf("clerk %s %s: %d", r[0], r[1], got)
		}
		if got := e.Do(officer, r[0], r[1], map[string]any{"name": "x"}, nil); got == 403 {
			t.Errorf("officer refused %s %s", r[0], r[1])
		}
	}
	e.Must(200, clerk, "GET", "/admin/legal-holds", nil, nil)
}
