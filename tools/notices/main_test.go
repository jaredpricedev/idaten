package main

import "testing"

// A dependency added without writing the notices again fails here, and so in CI.
func TestNoticesAreCurrent(t *testing.T) {
	if err := run("../..", "web/node_modules", true); err != nil {
		t.Fatal(err)
	}
}
