### Added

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
