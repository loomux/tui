# Changelog

All notable changes to `loomux`, the Loomux terminal client
(loomux/tui), are documented here. The format follows
[Keep a Changelog](https://keepachangelog.com/en/1.1.0/), and the client
uses [Semantic Versioning 2.0.0](https://semver.org/spec/v2.0.0.html) on
its own version line, apart from the server's and the web client's: see
[`docs/release.md`](docs/release.md). Each release is a tag on `main`
whose binaries and notes are on its GitHub release; this file has the
curated milestones.

## [Unreleased]

What's coming waits in [`changes/`](changes/), one file per pull
request, until the next milestone folds it in here. The first is 0.1.0.

## [0.1.0] - 2026-12-19

### Added

- `enter` on the list, and `loomux open ID`, open the conversation
  screen: the messages, the live stream, the tasks' status and, with
  `p`, a task's transcript. `esc` goes back to the list, which goes on
  polling behind the conversation and is polled at once on the way back.
  A refused token (401) closes the conversation and stops the polling,
  and the list says to sign in again (LOOM-261).
- `loomux version` prints the client's version and the `github.com/Loomux/server`
  release it is pinned to (LOOM-276). It is the only subcommand so far; any
  other invocation prints usage and exits 2.
- Releases (LOOM-278): every merge to `main` publishes the next patch
  pre-release, and a milestone (0.1.0, each MINOR) is a `vX.Y.0` tag a
  person pushes. Each release builds `loomux` for Linux and macOS (amd64
  and arm64) with its version stamped in, and publishes the binaries on
  a GitHub pre-release with `SHA256SUMS` and a build provenance
  attestation for each (`gh attestation verify`). `CHANGELOG.md` holds
  the milestones. How releases work is in `docs/release.md`.
- The config file, `$XDG_CONFIG_HOME/loomux/config.toml`, with profiles
  chosen by `--profile`, `LOOMUX_PROFILE` or `default_profile`, and
  `LOOMUX_SERVER` to override the server URL (LOOM-279). Server URLs
  must be `https://`; `http://` is accepted only for loopback. The config
  never holds a token: unknown keys are errors.
- Token stores (LOOM-279): the OS keyring by default, or, with
  `token_store = "file"`, a `0600` file per profile under
  `$XDG_STATE_HOME/loomux/`. A file with wider permissions is refused.
  Without a keyring, `loomux` says how to opt in to the file store and
  never falls back on its own. No command uses them yet: `loomux login`
  comes next.
- A keymap (LOOM-280): every key is an action name with a vim-style
  default (`j`/`k`, `g`/`G`, `/` filter, `enter` open, `esc` back, `n`
  new, `a` attach, `w` watch, `y`/`n` answer, `x` cancel, `o` browser,
  `p` transcript, `?` help; in the composer `enter` sends and
  `alt+enter` adds a newline). `[keys]` in the config overrides any of
  them. An unknown action, an invalid key or two actions with the same
  key on one screen is an error at start, not silently ignored. `?`
  help is built from the effective map. No screen uses it yet: the home
  list comes next.
- `loomux login` signs a profile in from a browser, with no password in
  the terminal (LOOM-281). The terminal makes its own token and shows a
  link and a code. The link carries only the token's hash, and the
  web's `/link` page shows the same code before you approve. The token
  is never printed, and it is stored only once the server has accepted
  it: after ctrl+c, or 10 minutes without an approval, nothing is
  stored. The link is opened in a browser when there is a display and
  always printed; `--no-browser` only prints it. It needs server
  v0.3.151 or later and a web client with the `/link` page.
- `loomux logout` ends the session on the server and deletes the stored
  token. If the server can't be reached, the token is deleted all the
  same, and it says the session may still exist and exits 1.
- A stored token the server answers 401 to is deleted from the token
  store. `loomux login` then starts over; the screens will show "signed
  out" for it.
- The typed API client, `client/` (LOOM-282): the calls the TUI makes
  (conversations, send, dispatches, cancel, attach-info, takeover,
  heartbeat, release, transcripts, sessions, logout), the server's
  `{error, code}` envelope with each status's default for a code it
  doesn't know, and an auth proxy's page or redirect reported as such
  rather than as a parse error. It follows no redirect. A message is
  sent with an `Idempotency-Key` and retried with the same key, so it's
  never sent twice. The conversation stream reconnects with backoff
  (1 s doubling to 15 s) and drops a connection that misses three
  heartbeats. No command uses it yet.
- `loomux` with no command shows the list of conversations on the
  profile's server, attention-first like the web: needs you, running,
  then done, newest first. `tab` shows one group at a time, `/` filters
  as you type and `?` shows the keys in effect. The list polls every 5
  seconds (LOOM-283).
- The keymap's `apply` action (`enter`) keeps the list's filter; `back`
  (`esc`) clears it (LOOM-283).
- The conversation screen (LOOM-284): a conversation's messages, with
  replies rendered as markdown, kept current by its event stream (the
  turn in flight, its reply as soon as the stream has it, each task's
  status line). The header says `reconnecting…` once the stream has
  been down for 5 s, and the conversation is fetched again when it is
  back. Scrolling to the top loads older messages. `p` shows a task's
  transcript: what was sent to the agent, its answer and its pane at
  the end of each turn. Text from the server is drawn with its escape
  sequences removed. The keys are the keymap's, and `?` shows the ones
  in effect. No command opens the screen yet: the home list comes
  next.
- The conversation screen's composer (LOOM-285): `i` writes a message,
  `enter` sends it and `alt+enter` adds a line. `n` on the list opens a
  new conversation on the composer; with the list's filter kept on a
  workspace's name, its first message names that workspace to the
  router. A send that fails keeps the message, and sending it again uses
  the same `Idempotency-Key`, so a message that did reach the server
  runs once. A message sent while a turn is in flight shows that turn
  and stays in the composer. `x` (or `ctrl+c`) cancels the turn in
  flight after a `y`.
- `T` on the conversation screen takes the conversation back from the
  terminal driving it, as on the list.
- `ctrl+c` quits on the list and on the help (the new `exit` action), as
  `q` does. On a conversation and in the composer it cancels the turn in
  flight.
- Cards on the conversation screen (LOOM-286): what the conversation
  waits on you for, under the transcript, with the keys that answer it.
  An agent stopped at a permission, question or trust prompt shows its
  options: `1`-`9` chooses one, `y` and `n` answer yes and no, `r` writes
  your own answer and `a` attaches instead. An offer waiting for a yes
  shows what it would do: `y` and `n` answer it, with its id, so a stale
  offer is refused rather than taken as a new request. An agent stopped
  at a sign-in screen, a usage limit or an API error
  (`login_required`, `agent_rate_limited`, `agent_api_error`) shows the
  server's reason, with the limit's reset time, and what its pane shows;
  `a` attaches to sign in or look. An answer goes as a message with its
  own `Idempotency-Key`, sent again with the same key while it may not
  have arrived.
- `a` on the conversation screen attaches to its agent, as on the list,
  and the attach's questions are asked over the conversation.
- `loomux attach <conversation|task>` (or `--task ID`) attaches this
  terminal to an agent's tmux session, always under a hold: the server
  knows who is in the pane and types nothing into it meanwhile. It runs
  the first of the server's attach commands whose program is on `PATH`
  (`kubectl`, `docker`, `ssh`, or `tmux` on the server's own machine),
  directly and never through a shell, and asks about the next one when a
  command fails at once. The hold is renewed every 15 seconds and
  released when the command ends, also on `SIGINT`, `SIGTERM` and
  `SIGHUP`. When the hold ends another way (taken back, taken over,
  expired, signed out), the attach is ended and `loomux` says which. A
  task another client holds is taken only after a yes, or with
  `--force`. On Linux the attach command is hung up if `loomux` is
  killed (LOOM-287).
- `[attach] prefer` in the config lists the ways in to use, the most
  preferred first, and `[attach.kubectl] context` adds `--context` to a
  kubectl command (LOOM-287).
- `a` on a conversation in the list attaches to its agent. Outside tmux
  the list leaves the terminal to the attach command and is back when
  you detach, saying what happened. Inside tmux the attach gets a tmux
  window of its own, named for the workspace, and the list stays up. A
  task another client holds is taken only after a yes on screen. A
  server that can't attach yet, and a machine that can run none of the
  server's commands, get the commands as text (LOOM-288).
- `[attach] mode` in the config chooses how the list attaches: `auto` (a
  tmux window inside tmux, else on this terminal), `inline` or `window`
  (LOOM-288).
- `loomux attach --keep-open` waits for enter after a failure, and after
  `ctrl+c` when the hold couldn't be released, for a window that closes
  with the command (LOOM-288).
- `loomux open ID` starts the list on that conversation, as the web's
  "open in terminal" command will show it. Until the conversation view
  lands it puts the cursor on the conversation's row (LOOM-289).
- `o` on the list opens the conversation in the browser, at
  `<server>/conversations/<id>`. Over ssh, or with no display, it shows
  the link to copy instead (LOOM-289).
- `T` on a conversation driven from another terminal takes it back: the
  server detaches that terminal and hands the task back, and the list
  says from whom. On such a row the footer shows who holds it and since
  when. The keymap's new action is `take_back` (LOOM-289).
- `docs/install.md`: downloading a release, checking it against
  `SHA256SUMS` and its build provenance attestation, putting it on
  `PATH`, and `go install` (LOOM-290).
- The README's server versions table: the oldest Loomux server each
  `loomux` release needs (LOOM-290).
- `w` on the list or on a conversation, and `loomux attach --watch`,
  watch an agent read-only: a watch hold, under which the agent keeps
  working and its status is left alone, and the server's read-only
  attach command (`tmux attach -r`). A command runs only when the server
  answered with a watch hold, and only if all it does is attach
  read-only to the task's session (no second command, shell or `ssh`
  option besides, checked word by word): any
  other hold is given back at once, and a server that can't watch
  (`400 unsupported_mode`, no takeover route, or a hold of another mode)
  is said to be one, with no command offered in its place. For
  `409 watch_unsupported` the server's own text is shown (LOOM-291).
- Detached from a watch, `loomux` asks whether to drive the task now: a
  yes takes the drive hold, then gives the watch back, and attaches
  writable. Inside tmux, `a` on a task the list opened a watch window
  for closes that window before it attaches (LOOM-291).
- A conversation's task line names who watches it: `👁 watched from
  laptop` (LOOM-291).
- A profile with `warn = true` names itself in the header in a warning
  colour (`⚠ prod`), on the list and on a conversation. Sending a
  message (answering a card too), attaching, watching and taking back
  each ask `On prod: … Continue?` first, and go on only on `y` (never
  on enter, space or tab, whatever the keymap binds to `yes`; this goes
  for cancelling a turn and taking over a held task too). A question
  never replaces another one on screen; a watch
  asks again, by the profile's name, before it is upgraded to a drive.
  `loomux attach` on such a profile asks too, unless given `--yes`,
  which the list passes to the tmux window it opens after asking
  (LOOM-292).
- The Loomux banner at the top of the README (LOOM-300).
- `loomux agents` and `loomux agents sign-in` (LOOM-344): the agent CLIs
  on the server's machines and their sign-in, and an agent's sign-in
  itself. `sign-in` opens the agent CLI's own login on a machine (server
  LOOM-316) and prints the login URL to open or copy without attaching
  (server LOOM-317), the attach commands, the hint that the pasted code
  won't echo and the command that prints the sign-in screen again. Then it
  waits for the sign-in and says whether it finished, failed or closed.
  The login URL is never stored or logged.
- On start the list asks the server's `GET /version`; a server whose
  `api_version` isn't the one this client speaks gets a persistent,
  non-fatal warning under the header, on the list and in a conversation.

### Changed

- The client is built and tested against server v0.4.3, which makes the
  list rows' `held_by` and `pending_confirmation_id` and the tasks'
  `hold` (S6) part of `client/testdata/uses.txt`, so the contract tests
  cover them (LOOM-261).
- The client is built and tested against server v0.3.155, the first
  release with `api/apitest`, and on Go 1.27.4, which that release
  requires.
- The client is built and tested against server v0.4.7, for the sign-in's
  `login_url` and `capture_command`.

### Fixed

- The tmux window `a` opens is named for the workspace even when the
  workspace names haven't arrived yet: the attach waits for them instead
  of naming the window after the start of the workspace's id (LOOM-261).
- The API's 401 deletes the stored token even when it answers a request
  that was still on its way as the screens ended: the list's poll, the
  workspaces, an attach's task lookup, a take back and the open
  conversation's fetches and stream reads are waited for, a few seconds at
  most, and their answers kept, as a takeover's already was. A stream
  closed with the API's 401 already received still reports it, and an
  answer's 401 is applied whatever became of the view that asked it,
  including a transcript or conversation left before the answer arrived
  (LOOM-261).
- The list, its take back and attach, `loomux attach`, and the cleanup
  when quitting delete the stored token when the API answers a request
  made with it with its own 401, and say to run `loomux login`. A failed
  release still says the hold may remain until its lease runs out. The
  token is compared and deleted in one step, so a login in another
  terminal keeps its new token (LOOM-261).
- The README banner: the thread running in from the left edge now joins the l as one continuous stroke, with no
  notch where the two used to meet (LOOM-300).
- `loomux open ID` opens a conversation outside the newest 100,
  fetching it directly, instead of saying it isn't in the list.

### Security

- Built with Go 1.27.5 and `golang.org/x/net` v0.64.0, which fix
  GO-2026-7052 in the HTTP/2 client that every request to the server
  goes through.

[Unreleased]: https://github.com/loomux/tui/compare/v0.1.0...HEAD
[0.1.0]: https://github.com/loomux/tui/releases/tag/v0.1.0
