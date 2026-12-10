# Agent sign-in fixtures

Answers of loomux/server **v0.4.7** (LOOM-316, LOOM-317), recorded from
its own API handlers (`api/apitest` with `api.WithAgentSignIns` and
`api.WithTargetProber` fakes), not written by hand. Each file is
`{"status": <HTTP status>, "body": <the answer>}`. Times are shifted so the
recording's "now" is 2026-12-10T12:00:00Z; their order is kept. The login
URL's client id, challenge and state are placeholders.

| File | Call | What it shows |
|---|---|---|
| `targets.json` | `GET /targets` | the one machine, `build` |
| `signin-opened.json` | `POST /targets/{id}/agents/claude-code/sign-in` | a new sign-in on a remote machine, with `login_url` and the ssh attach command |
| `signin-opened-local.json` | same | the same on a local target: no `attach_commands` |
| `signin-reused-no-url.json` | same | the session already open, an expired sign-in recorded, no URL read |
| `signin-already-signed-in.json` | same | a signed-in agent: nothing opened |
| `signin-not-installed.json` | same | `409 agent_unavailable` |
| `signin-unreachable.json` | same | `502 target_unreachable` |
| `probe-waiting.json` | `POST /targets/{id}/probe` | still signed out, the session open (no `login_url`: never stored) |
| `probe-signed-in.json` | same | signed in, the session closed by the server |
| `probe-failed.json` | same | a new `invalid_credentials` problem |
| `probe-closed.json` | same | the session gone while still signed out |
| `agents-list.json` | `GET /targets/{id}/agents` | the stored list: the open sign-in without its URL |
