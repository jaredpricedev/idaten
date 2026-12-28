// Package work is Jira, boards and playbooks.
package work

import "muster/internal/core"

func Register(app *core.App) {
	registerJira(app)      // jira*.go
	registerBoards(app)    // boards.go
	registerPlaybooks(app) // playbooks.go, runs.go
}
