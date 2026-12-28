// Package chat is teams, channels, messages, threads, search and catch-up.
package chat

import "muster/internal/core"

func Register(app *core.App) {
	registerPeople(app)   // people.go: users, groups, bootstrap, presence
	registerChannels(app) // channels.go: teams, channels, members, sections, bookmarks
	registerMessages(app) // messages.go and friends
}
