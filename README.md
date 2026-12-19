<picture>
  <source media="(prefers-color-scheme: dark)" srcset="docs/brand/banner-dark.svg">
  <img alt="Loomux" src="docs/brand/banner-light.svg" width="100%">
</picture>

# loomux/tui

`loomux`, the terminal client for [Loomux](https://github.com/loomux/server).
It shows an attention-first list of conversations and lets you chat with a
live stream and answer blocked prompts and offers. You can also attach to a
running agent's tmux session from your own terminal and hand work back to
the web client.

## Status

**Pre-release, not usable yet.** So far there are `loomux login`,
`loomux logout` and `loomux version`, plus the config file, the token
stores, the keymap, the list of conversations (from which, or with
`loomux attach`, a terminal attaches to an agent or watches it), the conversation
screen with its composer and cards, `loomux open`, which starts on it,
and `loomux agents`. The rest is added ticket by ticket, following the
build plan in the design.

## Design

The design is
[`docs/design/tui-client-design.md`](https://github.com/loomux/server/blob/main/docs/design/tui-client-design.md)
in `loomux/server`. It stays in that repository, together with every API
change, because that's where the API is.

## Installing

[`docs/install.md`](docs/install.md) covers downloading a release,
checking its checksum and attestation, putting it on your `PATH`, and
`go install`.

## Server versions

`loomux` works with the Loomux server release it is pinned to, or a
later one on API v1. `loomux version` prints the pin, and each release's
notes end with it. Later servers only add to API v1, so the pin is the
oldest server a release is built and tested against.

| loomux | Loomux server |
|---|---|
| `main` (the next release) | 0.4.7 or later |
| 0.1.0 | 0.4.7 or later |

A pin bump updates the `main` row, and cutting a milestone adds a row
for it ([`docs/release.md`](docs/release.md)).

## Building from source

You need Go at the version in `go.mod` or later.

```sh
git clone https://github.com/loomux/tui.git
cd tui
go build ./cmd/loomux
./loomux version
```

`loomux version` prints the client's version and the
`github.com/Loomux/server` release it is pinned to, for example:

```
loomux v0.0.0-20261105205442-e9cf01ab4ff8
server pin v0.3.143
```

A release build ([`docs/release.md`](docs/release.md)) prints its release
version. A build from a git checkout
prints the pseudo-version Go stamps from the commit, and a build with no
version information prints `dev`.

The client pins the server as a Go module requirement on a release tag.
Only test files import it, and none of it is linked into the binary. After
bumping the pin (`go get github.com/Loomux/server@v0.3.N`), run
`go generate ./...` to update `internal/version/serverpin.go`. A test fails
if it doesn't match `go.mod`.

## The list

`loomux` with no command shows the conversations on the profile's
server, attention-first, as the web does: what needs you (a blocked
prompt, an agent waiting for your next message, a conversation driven
from a terminal, an offer waiting for a yes), then what's running, then
what's done, the newest first in each. A row shows the status, the
workspace, the first message and how long ago it last changed.

- `tab` shows only what needs you, what's running or what's done, then
  all again.
- `/` filters as you type: every word must be in the row's message,
  workspace or status. `enter` keeps the filter, `esc` clears it.
- `enter` opens the conversation: see
  [A conversation](#a-conversation).
- `a` attaches to the conversation's agent, and `w` watches it
  read-only: see [Attaching to an agent](#attaching-to-an-agent) and
  [Watching an agent](#watching-an-agent).
- `o` opens the conversation in the browser. Over ssh, or with no
  display, the list shows the link to copy instead.
- A conversation driven from another terminal shows `⌨ held:` and that
  terminal's name. `T` takes it back: the server detaches that terminal,
  and the task takes messages again. One that clients watch read-only
  says how many: `running, 2 watching`.
- `n` starts a new conversation: see [A conversation](#a-conversation).
  With the filter kept on a workspace's name, its first message names
  that workspace to the router, which still decides where it goes.
- `q` or `ctrl+c` quits.
- `?` shows the keys in effect.

`loomux open ID` opens that conversation as soon as the first list is
in: the command the web shows next to a conversation. `back` (`esc`)
then shows the list, on it.
A conversation that isn't among the newest 100 can't be opened yet; the
list says so. `--profile` works with it as it does without a command.

The list polls the server every 5 seconds. It needs a token stored for
the profile, which `loomux login` will store.

## A conversation

`enter` on the list, or `loomux open ID`, shows a conversation: its
messages, with replies rendered as markdown, the turn in flight and the
status of its tasks, kept current by the conversation's event stream.
The header says `● live` while the stream is connected, and
`reconnecting…` once it has been down for 5 seconds.

- `i` writes a message in the composer under the transcript: `enter`
  sends it, `alt+enter` adds a line, and `esc` stops writing and keeps
  the draft. `n` on the list opens a new conversation on the composer;
  the server makes it with the first message.
- A send that fails keeps the message. `enter` sends it again with the
  same `Idempotency-Key`, so a send that did reach the server isn't run
  twice; an edited message is a new one. While a turn is in flight the
  server takes no other message: the screen shows that turn and keeps
  yours to send once it ends.
- `x` (or `ctrl+c`, also while writing) cancels the turn in flight, after
  a `y`.
- `T` takes the conversation back from the terminal driving it.
- A card under the transcript shows what the conversation waits on you
  for, with the keys that answer it:
  - an agent stopped at a permission, question or trust prompt: `1`-`9`
    chooses an option, `y` and `n` answer yes and no, `r` writes your own
    answer in the composer, and `a` attaches instead;
  - an offer waiting for a yes (run a command, install an agent, clone a
    repository, create a machine): `y` or `n`, which the server takes as
    the answer to that offer only, never to a later one;
  - an agent the server stopped at a sign-in screen, a usage limit or an
    API error: what its pane shows, the reset time of a limit, and `a`
    to attach and sign in or look.

  Each key sends the message the server reads as that answer. An answer
  that may not have arrived goes again with the same `Idempotency-Key`
  when you press its key again, so it lands once.
- `a` attaches to the conversation's agent, and `w` watches it, as on
  the list. A task's line names who watches it: `👁 watched from
  laptop`.
- Scrolling up to the top loads older messages.
- `p` shows a task's transcript: what was sent to the agent, its answer
  and its pane at the end of each turn.
- `esc` goes back to the list, which is polled at once, and `q` quits.
  `ctrl+c` here cancels a turn rather than quitting.
- `?` shows the keys in effect.

Opening the browser from this screen isn't here yet. When
the server no longer accepts the token, the conversation closes, and the
list says to sign in again.

## Configuration

The config file is `$XDG_CONFIG_HOME/loomux/config.toml`. Without
`XDG_CONFIG_HOME` it is `~/.config/loomux/config.toml`, or
`~/Library/Application Support/loomux/config.toml` on macOS:

```toml
default_profile = "test"
token_store = "keyring"  # or "file"

[profiles.test]
server = "https://loomux.example.net"

[profiles.prod]
server = "https://loomux.example.org"
warn = true
```

- **Profiles.** `--profile`, then `LOOMUX_PROFILE`, then
  `default_profile` choose the profile, and a config with a single
  profile uses it. `LOOMUX_SERVER` overrides the profile's server URL. It
  also works with no config file, as profile `default`.
- **Production profiles.** `warn = true` marks a profile you don't
  want to act on by accident. Its name is drawn in the header in a
  warning colour (`⚠ prod`), and sending a message (answering a card
  too), attaching, watching and taking back each ask first: `On prod:
  send this message. Continue? y/N`. Only `y` goes on (the keymap's
  `yes`, if it is one printable key: never enter, space or tab, which
  you may press again as the question comes up). A question never takes
  the place of one already on screen: an attach whose agent is found
  while you answer another is dropped, and says so. Reading asks
  nothing. `loomux attach` asks too; `--yes` skips the question for a
  caller that asked already, as the list does before it opens an
  attach's tmux window.
- **HTTPS only.** A server URL must be `https://`. `http://` is accepted
  only for `localhost` and loopback addresses. A URL without a scheme is
  refused, and the error suggests the `https://` form.
- **No token in the config.** An unknown key is an error, and a key like
  `token` is refused outright.
- **Token store.** `token_store = "keyring"`, the default, keeps the token
  in the OS keyring: Secret Service on Linux (GNOME Keyring, KWallet,
  KeePassXC) or the Keychain on macOS. Where there's no keyring, `loomux`
  stops and tells you how to opt in to the file store; it never falls
  back on its own. `token_store = "file"` keeps the token in a `0600` file
  per profile under `$XDG_STATE_HOME/loomux/` (default
  `~/.local/state/loomux/`), in a `0700` directory. A token file or
  directory with wider permissions is refused, not used. Every start
  warns that the token is in a plain file.

### Keys

Every key is an action with a vim-style default, and `[keys]` replaces
any action's keys with a key or a list of keys:

```toml
[keys]
attach = "A"
send = "ctrl+s"
cancel = ["x", "ctrl+c"]
```

Keys are written as Bubble Tea names them: a character (`a`, `A`, `?`),
a named key (`enter`, `esc`, `tab`, `space`, `backspace`, `delete`,
`up`, `pgdown`, `home`, `f1` to `f20`, …), or `ctrl+`, `alt+` or (with a
named key) `shift+` before one. An unknown action, something that isn't
a key, or two actions with the same key on one screen stops `loomux` at
start with an error that names them. In the composer and the list's
filter a key that types text types it, so `send`, `newline`, `cancel`,
`back` and `apply` each need a `ctrl+`, `alt+` or named key. `quit`
and `exit` are both quit: `exit` is `ctrl+c`'s, on the screens where
`ctrl+c` doesn't cancel a turn. `choose`'s keys pick options 1, 2, 3… in order. `?` shows the keys
in effect on the current screen.

| Action | Default keys | Screens | What it does |
|---|---|---|---|
| `up` | `k` `up` | list, conversation, transcript, help | move up |
| `down` | `j` `down` | list, conversation, transcript, help | move down |
| `page_up` | `pgup` `ctrl+u` | list, conversation, transcript, help | page up |
| `page_down` | `pgdown` `ctrl+d` | list, conversation, transcript, help | page down |
| `top` | `g` `home` | list, conversation, transcript, help | go to the top |
| `bottom` | `G` `end` | list, conversation, transcript, help | go to the bottom |
| `open` | `enter` | list | open the conversation |
| `back` | `esc` | list, conversation, composer, transcript, help, filter | back |
| `filter` | `/` | list | filter |
| `apply` | `enter` | filter | keep the filter |
| `next_group` | `tab` | list | show needs you, running, done or all |
| `new` | `n` | list | new conversation |
| `attach` | `a` | list, conversation | attach to the agent |
| `watch` | `w` | list, conversation | watch the agent (read-only) |
| `browser` | `o` | list, conversation | open in the browser |
| `take_back` | `T` | list, conversation | take it back from the terminal driving it |
| `transcript` | `p` | conversation | show the task's transcript |
| `cancel` | `x` `ctrl+c` | conversation, composer | cancel the turn in flight |
| `yes` | `y` | conversation | answer yes |
| `no` | `n` | conversation | answer no |
| `choose` | `1-9` | conversation | choose an option by its number |
| `reply` | `r` | conversation | reply with text |
| `compose` | `i` | conversation | write a message |
| `send` | `enter` | composer | send |
| `newline` | `alt+enter` | composer | new line |
| `help` | `?` | list, conversation, transcript, help | help |
| `quit` | `q` | list, conversation, transcript, help | quit |
| `exit` | `ctrl+c` | list, help | quit |

## Signing in

`loomux login` signs a profile in from a browser, with no password in the
terminal. It needs server v0.3.151 or later and a web client that has the
`/link` page.

```
$ loomux login
Signing in to profile "test" (https://loomux.example.net) as "laptop".

Open this link in a browser that is signed in to Loomux:

  https://loomux.example.net/link#h=ea866a75…17afffd0&label=laptop

Its page must show this code. Approve only if it does:

  7ESB-UHZP

Waiting for the approval, for up to 10 minutes (ctrl+c cancels)…
Signed in to profile "test" (https://loomux.example.net) as "laptop".
```

- **The token stays on the machine.** The terminal makes its own token
  and the link carries only its SHA-256 hash, in the part of the URL a
  browser doesn't send. The token is never printed, and it goes into the
  token store only once the server has accepted it.
- **Compare the code.** Approve only when the page shows the code your
  terminal is showing right now. A link that someone sends you is for
  their terminal, not yours.
- **The link is printed as well as opened.** It opens in your browser
  when there is a display (`xdg-open`), or with `open` on a Mac you're
  sitting at (not over ssh). On a remote machine, or with `--no-browser`,
  open the printed link in any browser that is signed in to Loomux. The
  label is the machine's host name.
- **Nothing is stored unless it's approved.** After ctrl+c, or 10 minutes
  without an approval, the terminal holds no token. If the link is
  approved after that, choose Undo approval on its page.
- **`loomux login` again** says you're signed in. If the server no
  longer accepts the stored token (revoked from the web, or expired),
  the token is deleted and the login starts over.

`loomux logout` ends the session on the server, then deletes the token.
If the server can't be reached, the token is deleted all the same, and
`loomux` says that the session may still exist: revoke it in the web
under Settings → Devices. It exits 1 in that case.

Both take `--profile NAME`.

## Attaching to an agent

`a` on a conversation in the list, or `loomux attach`, attaches a terminal
to the conversation's agent: its own Claude Code or Codex screen, in its
tmux session on the machine it runs on.

```sh
loomux attach CONVERSATION     # the conversation's open agent
loomux attach --task TASK      # a task by its id
```

Detach with tmux's own `prefix d` (`C-b d` by default). Inside your own
tmux, press the prefix twice so it reaches the agent's tmux: `C-b C-b d`.
The agent keeps running, and Loomux has it back.

- **Always under a hold.** Before it attaches, `loomux` takes a hold on
  the task. The server then knows who is in the pane: the other clients
  show it, and nothing automated types into the pane meanwhile. `loomux`
  renews the hold every 15 seconds and releases it when the attach
  command ends, also when a signal ends it. If `loomux` itself is killed,
  the hold runs out within 45 seconds and the server detaches the
  session; on Linux the attach command is hung up at once as well.
- **A working agent.** Attaching to an agent in the middle of a turn ends
  that turn for Loomux. What the agent finishes reaches the conversation
  once you have detached.
- **The command comes from the server:** `kubectl exec` or `docker exec`
  for a machine a plugin made, `ssh` for a remote host, `tmux` itself for
  a target on the server's own machine. `loomux` runs the first whose
  program is on your `PATH`, as it is and never through a shell. So you
  need what that command needs: your key on the host, a kubeconfig with
  exec rights, or access to the Docker engine. If the command fails at
  once (a non-zero exit within 2 seconds, or ssh's 255), `loomux` asks
  whether to try the next one.
- **Held by another client.** `loomux` says who has the task and asks
  before taking it, because that detaches them. `--force` takes it
  without asking.
- **A hold that ends another way.** When the task is taken back from the
  web, taken over from another terminal, or the hold runs out, `loomux`
  ends the attach and says which: `your hold expired at 14:31; the
  session was detached`.
- **Nothing to run.** If this machine can run none of the server's
  commands, `loomux` takes nothing and shows them with the reason. A
  server from before holds can't attach yet: `loomux` shows its command
  as text, to run by hand, and never runs it itself.
- **A release that fails.** If the release can't reach the server,
  `loomux` says so, and when the hold runs out by itself; the server
  then hands the task back. Nothing says a hold was released that
  wasn't: the list says it in its last line, or, when it is quitting,
  once it has ended.

### From the list

`a` attaches in one of two ways:

- **Here**, outside tmux: the list leaves the terminal to the attach
  command and is back when you detach, with what happened in its last
  line: `detached: the hold is released and the task is awaiting_input`,
  or how the hold ended.
- **In a tmux window of its own**, inside tmux: the list opens a window
  named for the workspace that runs `loomux attach` for the task. The
  window takes and releases the hold by itself and closes when you
  detach. The list stays up in its own window. If the window can't be
  opened, the attach happens here. The window gets the list's own
  settings for the server, the config and the token store, its `PATH`,
  and kubectl's and docker's (`KUBECONFIG`, `DOCKER_HOST`,
  `DOCKER_CONTEXT`, `DOCKER_CONFIG`). The rest of its environment is
  tmux's, as for any new window; if an attach command needs more of
  your shell's, set `mode = "inline"`.

What can't be attached to is said on screen. A task another client holds
is named, with a question (`y` or `n`) before it is taken. A server that
can't attach yet, and a machine that can run none of the commands, get
the commands as text. `esc` stops an attach that is still starting.

## Watching an agent

`w` on a conversation, or `loomux attach --watch`, looks at its agent
read-only: the same tmux session as an attach, but your keys don't reach
the agent, and its window keeps its size.

```sh
loomux attach --watch CONVERSATION
loomux attach --watch --task TASK
```

- **Nothing stops for you.** The agent keeps working and the router
  keeps typing into its pane: a watch takes no turn and changes no
  status. A task someone else drives can be watched too, without taking
  it from them. Other clients show who watches.
- **Under a watch hold,** renewed and released like an attach's. When it
  ends another way, `loomux` ends the watch and says how.
- **Only read-only commands.** `loomux` runs a command for a watch only
  when the server answered with a watch hold, and only one that does
  nothing but attach read-only to the task's session: `tmux -L <socket>
  attach -r -t <session>`, run directly, through `ssh` (no options but
  `-p` and `-t`) or through `kubectl exec … --` or `docker exec`. A
  command with anything more (a second command, a shell around it, an
  option that runs something) is skipped, and says why. A server that answers otherwise (one from
  before watch holds) gets its hold back at once, and `loomux` says
  `this server can't watch yet: upgrade it, or attach to drive`. A
  machine whose plugin has no read-only command gets the server's own
  text, which names the plugin and what to do.
- **Driving after watching.** When you detach from a watch, `loomux` asks
  `Drive it now?`. A yes takes the task to drive, then gives the watch
  back, and attaches again, writable. `a` on the list does the same for a
  task it opened a watch window for: it closes that window first.

### Settings

`[attach]` in the config file chooses how the list attaches and among the
server's commands:

```toml
[attach]
mode = "auto"                # auto: a tmux window inside tmux, else here
                             # inline: always here; window: a tmux window
prefer = ["ssh", "kubectl"]  # the ways in to use, the most preferred first

[attach.kubectl]
context = "my-cluster"       # adds --context to a kubectl command
```

Without `prefer`, every way in the server gives is tried in the server's
order: the plugin's first, then ssh. With it, a way it leaves out isn't
used.

`loomux attach` (with `--watch` too) exits 0 when you were attached and the hold was released,
128 plus the signal's number when a signal ended it, 2 for a usage error
and 1 for anything else. With `--keep-open` it waits for enter after a
failure, and after `ctrl+c` when the hold couldn't be released, so that a
window that closes with the command still shows why.

## Signing in an agent

An agent CLI on a machine (Claude Code, Codex) has to be signed in before
Loomux can run it there. `loomux agents` lists the agent CLIs on the
server's machines and their sign-in; `loomux agents sign-in` opens an
agent's own login on a machine and tells you how to finish it. It needs
server v0.4.7 or later.

```
$ loomux agents sign-in --target build --agent claude-code
Loomux opened the sign-in for claude-code on build.
The login URL, to open or copy without attaching:
  https://claude.ai/oauth/authorize?code=true&client_id=…
Attach and finish the login there:
  ssh: ssh dev@build.example.net -t 'tmux -L loomux attach -t loomux-signin-claude-code'
  on the machine: tmux -L loomux attach -t loomux-signin-claude-code
The code won't echo as you type it: paste it once, then press Enter.
If the login URL scrolls off, print the whole screen on the machine:
  tmux -L loomux capture-pane -p -J -S - -t loomux-signin-claude-code

Waiting up to 3m0s for the sign-in to finish; attach in another terminal (ctrl+c to stop waiting).

Signed in: claude-code on build is logged_in now.
```

- **Loomux never signs in for you.** The server runs the CLI's own login
  (`claude auth login`, `codex login --device-auth`) in a tmux session on
  the machine. You open the login URL, approve in the browser, attach in
  another terminal and paste the code there. It doesn't echo as you type.
- **The login URL** is in this answer only. The server reads it from the
  sign-in screen and never stores or logs it, and neither does `loomux`.
  When it couldn't be read, or the screen is too narrow and the URL
  scrolled off, the capture command prints the whole screen again.
- **The wait** re-checks the agent every 5 seconds and says when it is
  signed in, when the sign-in failed or its session closed (exit 1), or
  that it is still waiting after `--wait` (3 minutes; `--wait 0` doesn't
  wait).
- **Already signed in** opens nothing. `--restart` opens a fresh sign-in
  anyway (another account), or replaces one that's stuck.
- `loomux agents` shows what the last check found, and `--refresh`
  checks again. `--target NAME|ID` picks one machine.

## License

[MIT](LICENSE)
