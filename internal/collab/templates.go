package collab

// templates are returned to the client as initialText; the client puts them into the Yjs document.
var templates = map[string]struct{ title, text string }{
	"blank": {"Untitled", ""},
	"meeting": {"Meeting notes", `# Meeting notes

**Date:**
**Attendees:**

## Agenda

1. 

## Notes

## Decisions

## Actions

- [ ] Owner, action, due date
`},
	"runbook": {"Runbook", `# Runbook

**Service:**
**Owner:**
**Last tested:**

## When to use this

State the alert or symptom that leads here.

## Before you start

- Access needed:
- Tools needed:

## Steps

1. 

## Check that it worked

## Roll back

## Escalate

Who to contact, and when.
`},
	"incident-review": {"Incident review", `# Incident review

**Incident:**
**Severity:**
**Started:**
**Resolved:**
**Author:**

## Summary

## Impact

## Timeline

| Time | What happened |
|---|---|
|  |  |

## Contributing causes

## What went well

## What to improve

## Actions

- [ ] Owner, action, ticket, due date
`},
	"decision": {"Decision record", `# Decision record

**Status:** proposed
**Date:**
**Deciders:**

## Context

What problem is being solved, and what constrains the answer.

## Options

1. 

## Decision

## Consequences

What becomes easier, what becomes harder, and what to revisit.
`},
}
