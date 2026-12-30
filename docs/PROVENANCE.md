# Where Muster comes from

Checked 28 December 2026 on the branch that adds this file. These are facts and engineering judgements, not legal advice.

## Ours

The code in `cmd/`, `internal/`, `web/src/`, `deploy/`, `test/`, `tools/` and `docs/`, the icon and the drawings. The git history shows that it was written by an AI model (Claude) working for the repository's owner. How much copyright protects AI-written code is a question for a lawyer, and it affects how far any license can be enforced.

**There is no license yet.** The repository is public, so people can read it (and fork it on GitHub), but have no other right to use it.

| Option | Your employer or customer using it | Others reusing it | With the dependencies |
|---|---|---|---|
| All rights reserved (today) | Needs your written permission, unless they already own it | Not allowed | Fine; keep shipping their notices |
| MIT | Allowed; keep the notice | Anything, including closed products | Fine |
| Apache-2.0 | Allowed; keep notices, mark changed files. Includes a patent grant | Anything, including closed products | Fine |
| AGPL-3.0 | Allowed. If they change it and people use it over a network, those people must be offered the source | Only on the same terms | Fine: every shipped dependency can be combined with it |

Check first who owns the work. Employment and subcontract terms can give an employer or customer rights in it, and then the choice is not only yours.

## Third party

The full list, with versions, copyright lines and license texts, is [`web/public/third-party-notices.txt`](../web/public/third-party-notices.txt). A running server serves it at `/third-party-notices.txt`.

| License | What | What it asks |
|---|---|---|
| MIT, ISC, BSD | React, Radix, CodeMirror, Yjs, markdown-it, highlight.js, lucide (with parts from Feather), pgx, Go and others | Keep the copyright and license text |
| Apache-2.0 | DOMPurify, which offers "MPL-2.0 OR Apache-2.0"; we take Apache | Keep the license and notices |
| OFL-1.1 | Atkinson Hyperlegible Next and Mono fonts | Ship the license; do not sell the fonts alone. Neither declares a Reserved Font Name |
| Unicode-3.0 | Emoji names and search words | Keep the notice |
| 0BSD, Unlicense, public domain | tslib, wouter, time zone data | Nothing |
| PSF-2.0 | argparse: listed, but not in the build | Keep the notice |

No shipped library or font is GPL, AGPL, LGPL, BUSL, SSPL or CC-BY-SA. Two qualifications:

- **The container base image** (Red Hat UBI 9 micro) is expected to contain bash and coreutils (GPL) and glibc (LGPL). Muster is a static binary and links none of them; they are separate files in the same image. This list of contents is from public package lists, not from a scan of our image. The SBOM from the CI `scan` job is the check. Red Hat's [UBI FAQ](https://developers.redhat.com/articles/ubi-faq/) says images built on UBI may be redistributed under its EULA. The CA bundle copied from UBI minimal is Mozilla's list (MPL-2.0).
- **Build and test tools** are not shipped. `lightningcss` (MPL-2.0) minifies CSS during the build. The others are permissive (npm), or are separate programs: Go and Node images, PostgreSQL, Keycloak, Playwright, buildah, Helm and Trivy.

The chart ships one image, Muster's. PostgreSQL (through CloudNativePG), Keycloak, object storage, a TURN server and an AI server are yours to provide, under their own licenses. MinIO, which the docs name as one object store that works, is AGPL-3.0; Muster only speaks the S3 protocol to it.

## Formats Muster is compatible with

| Surface | Fields come from |
|---|---|
| Incoming webhooks | Slack and Mattermost's public webhook and attachment formats |
| Alertmanager, Grafana and Flux payloads | What those tools send |
| Outgoing webhooks and custom slash commands | The form Slack and Mattermost document publicly. `file_ids` and `root_id` were not found in the Mattermost documentation pages checked; Mattermost's `server/public/` model (Apache-2.0) has them |
| `X-Muster-Signature` | The same construction as Slack's public request signing |
| Jira | Atlassian's REST API |
| Bulk import | Mattermost's export file, checked against a real one, see below |

An early comment in `internal/admin/import.go` named a file of Mattermost's AGPL-3.0 server source as the reference for ten field names, so assume the first draft was written with that file in view. The comparison below found no copied code. The names now rest on two sources of their own. On December 28, 2026 an export was made with `mmctl export create` on an unmodified Mattermost Team Edition 11.11.6: it holds `deleted_at`, `edit_at`, `is_pinned`, `owner`, `participants` and `thread_followers`. The other four, `priority`, `requested_ack`, `acknowledgements` and `acknowledged_at`, need a paid license; they are in Mattermost's public API reference. Check those four against an export from your own Enterprise server. A reader has to use the names the file uses; whether anything more is needed is for a lawyer.

## Comparison with Mattermost

Muster was compared with Mattermost's server, web app, API description, docs and end-to-end tests (commit `b856fe51`).

1. Code: comments and spaces removed, then every run of 12 or more identical tokens. 2,448 runs; the longest has 31.
2. Code with names and literals blanked: runs of 40 or more. 172 runs, the longest being lists (highlight.js language imports, struct fields being scanned, component state).
3. Prose, comments and interface text: runs of 8 or more words. 24 runs, the longest being a standard HTML header.
4. Interface strings of 4 or more words equal to a string in Mattermost's English translation files: 8. Seven were reworded; "must be a number" stays.

The long runs that were read are standard Go, React and CSS constructions, or names dictated by a library or a format. Not every short run was read one by one. Drawings in Muster share no path data with Mattermost's. Also changed: four example account IDs in the fake Jira that matched Atlassian's documentation examples.

This compares with one product only. It cannot show that no line resembles other public code, and it did not compare against Slack, Jira, Grafana or Alertmanager sources or docs.

## Names and look

Product names are used only to say what Muster works with or imports from. The trademark note is in the README and the notices file. Mattermost's license file says use of its mark needs approval; whether naming it in a comparison (`PARITY.md`) needs that is for a lawyer.

Muster's own: the Atkinson Hyperlegible type (a public font), the cool grey and teal palette, the flag icon, and the notched yellow flag meaning "this needs you". Sidebar, channels, threads and a side panel are the common shape of chat programs. Two overlaps to know about, besides the name:

- **"Catch up"** is also what Slack calls a feature for going through unread messages.
- **"Playbooks"** and **"Boards"** are Mattermost feature names, and also ordinary words.

The flag yellow was `#FFC629`, a value one well-known brand uses. It is now `#F6C11D`, chosen here.

### The name needs a decision

"Muster" is an ordinary word, but other software uses it, some of it close to this. Found with two web searches on December 28, 2026, which is not a trademark search:

| Who | What | How close |
| --- | --- | --- |
| [MUSTR](https://trademarks.justia.com/900/18/mustr-90018290.html), Adyton PBC | A registered United States trademark (6635496) for a mobile app: readiness, accountability, quick team status checks, for defense and commercial use | Close: nearly the same word, software, teams, defense |
| [Muster by Sandboxx](https://www.sandboxx.us/?p=85245) | Messaging between military recruiters and recruits | Close: the same word, and messaging |
| [Muster](https://www.getapp.ca/software/128931/muster) | Advocacy campaign software, since 2014 | The same word, another purpose |
| [The Muster App](https://apps.apple.com/app/muster-mate/id6761835361) | Safety roles on yachts | The same word, another purpose |

Inside one organization this matters little. Before it is offered to anyone outside, pick another name or have a trademark lawyer clear this one. The name people see is a setting (Administration, Settings, Site name). The binary, chart, environment variables and `muster_` metrics keep the working name until somebody renames them.

## Keeping it clean

1. Do not copy code, text, styles or artwork from copyleft (GPL, AGPL, LGPL, SSPL) or closed products, Mattermost and Slack included. Do not open their source while writing the same feature. This applies to AI assistants too: say so in their instructions.
2. Learn a format from public documentation or from data your own systems send. Write down which, next to the code.
3. Before adding a dependency, read its license file. Permissive ones only; anything else needs the owner's decision and an entry in `allowed` in `tools/notices/main.go`.
4. After adding or updating one, run `npm ci` in `web`, then `go run ./tools/notices`, and commit the result. `go test ./...` fails if the list is out of date.
5. An added font, icon set, image, sound or data file does not show up in the lock file unless it is a package. Add it to `tools/notices` by hand.
6. Use your own words for interface text, and invented names and IDs in test data.
