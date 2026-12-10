### Added

- `loomux agents` and `loomux agents sign-in` (LOOM-344): the agent CLIs
  on the server's machines and their sign-in, and an agent's sign-in
  itself. `sign-in` opens the agent CLI's own login on a machine (server
  LOOM-316) and prints the login URL to open or copy without attaching
  (server LOOM-317), the attach commands, the hint that the pasted code
  won't echo and the command that prints the sign-in screen again. Then it
  waits for the sign-in and says whether it finished, failed or closed.
  The login URL is never stored or logged.

### Changed

- The client is built and tested against server v0.4.7, for the sign-in's
  `login_url` and `capture_command`.
