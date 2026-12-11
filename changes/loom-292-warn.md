### Added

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
