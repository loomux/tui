### Added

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
