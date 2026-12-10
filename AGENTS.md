# loomux/tui: the Loomux terminal client

This repo is `loomux`, the terminal (Bubble Tea) client for **Loomux**. Loomux
is a chat-driven interface to on-demand, tmux-backed coding agents. The
server, its API and its web client live in `loomux/server` and `loomux/web`.
This client talks to the server only over its public HTTP API (`/api/v1`).

`CLAUDE.md` is a symlink to this file.

## Local overlay

`AGENTS.local.md` is the maintainer's local overlay. It is git-ignored and
never committed. It names the maintainer's trackers, the handoff tool and its
mailbox, local paths and machine-specific notes, which don't belong in a
public repo. **If it exists, read it before you start work: its rules apply
as if they were written here.** Look for it next to this file and, in a
linked git worktree, in the main working tree (the first path that
`git worktree list` prints), where it usually is. The import below loads
only the copy next to this file, so in a worktree read the main tree's copy
yourself. Commit nothing from it, and quote none of it in code, docs,
commit messages, PR or issue text.

@AGENTS.local.md

## Design

The approved design is `docs/design/tui-client-design.md` in
**`loomux/server`**, not in this repo. It is the authority for this client:
its architecture, the repository layout, versions and compatibility,
releases, and the build plan (tickets R1-R3, T1…). If building something
shows the design needs to change, don't silently diverge. Say so in your
handoff (see below), and the change goes to the design doc through a PR in
`loomux/server`.

## Status

**Pre-release.** R1 (repository bootstrap) gives the module, `cmd/loomux`
with only `version`, and the generated server pin. R2 adds CI. R3 adds
releases (`docs/release.md`): every merge to `main` is a patch
pre-release, and a person pushes a milestone's `v*` tag. A pull request
or another branch never publishes.

## The server pin

- `go.mod` requires `github.com/Loomux/server` at a **release tag**
  (`v0.3.N`): never a pseudo-version, never a `replace` directive. To develop
  against an unmerged server change, use a local `go.work` that points at a
  server checkout. It is git-ignored and never committed.
- **Only `_test.go` files import the server.** None of it may be linked
  into the binary.
- After bumping the pin (`go get github.com/Loomux/server@v0.3.N`), run
  `go generate ./...` and commit `internal/version/serverpin.go`. A test
  fails if it doesn't match `go.mod`.
- A cross-repo feature merges in the server first and gets its tag. Then the
  client PR bumps the pin together with the code that uses the new API.

## Maintainer's trackers and handoffs (critical)

- The maintainer tracks this work in private trackers and notes that live
  outside this repository. **Never write to them in any way** (create,
  update, close, delete, comment, relabel, change settings), and don't
  improvise REST or token access to them, even if credentials are visible
  in context. Only the maintainer's own tooling writes there.
- When you finish (or get blocked on) ticket-relevant work, report it
  through the handoff process the local overlay describes. The body: what
  you did, commits and PRs, verification evidence, blockers, and what
  remains.
- Do any start-of-session steps the overlay lists before starting new work.
- **No overlay in either place?** Then you don't have the handoff process:
  don't guess one. Stop and ask the person who started you how to report.

**Where things go on GitHub:**

- Issues about the terminal client live in **`loomux/tui`**.
- Any API change (a new route, field or error code the client needs) goes
  to **`loomux/server`**, as an issue or PR there, never as a workaround in
  the client. The design doc changes there too.
- Nothing in this workspace edits `loomux/server` or `loomux/web`.

## Public repository

This repo is public. Commit no internal host names, IP addresses, usernames
or personal paths: not in code, tests, docs, changelog fragments, commit
messages or PR text. Use `example.net` / `example.org` hosts in examples.

## Engineering

- Go at the version in `go.mod`; `gofmt`, `go vet` and `go test -race ./...`
  are clean before a PR.
- CI (`.github/workflows/ci.yml`) runs those plus `go mod tidy -diff`,
  the generated pin, "the server isn't linked in", the changelog check and
  `govulncheck`, all on the toolchain `go.mod` names. The pin rules and
  the `uses.txt` contract check are Go tests, so they run locally too.
  `server-main.yml` runs the tests nightly against the server's `main`;
  it blocks nothing. `release.yml` runs only on a push to `main` or of a
  `v*` tag, and only it may write to the repository or attest
  (`TestOnlyMainAndTagsPublish`).
- Each PR with a user-visible change adds a changelog fragment in
  `changes/` (see `changes/README.md`).
- Add a dependency only when code uses it. The UI stack (Bubble Tea,
  Bubbles, Lip Gloss, Glamour) is in `go.mod` since T4/T5, so a new screen
  doesn't need another one.
- Standard engineering workflow applies (TDD, etc.). Don't reopen decisions
  the design settled without a concrete reason found while building.

## Running the tests

```sh
CI=1 GOWORK=off go test -race ./...
```

- `CI=1` for the test gate: `internal/tmuxtest` (T8) fails without tmux.
- `GOWORK=off` unless you use a local `go.work`.
- The local overlay may require a bounded way to run `go` on a shared
  machine. Use it when it does.
