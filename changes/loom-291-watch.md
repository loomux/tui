### Added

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
