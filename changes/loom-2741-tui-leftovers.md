### Added

- On start the list asks the server's `GET /version`, and a server whose
  `api_version` isn't the one this client speaks gets a persistent,
  non-fatal warning under the header (Loomux #2741).

### Fixed

- `loomux open ID` opens a conversation outside the newest 100,
  fetching it directly, instead of saying it isn't in the list
  (Loomux #2741).

### Changed

- `AGENTS.md`: the UI stack (Bubble Tea, Bubbles, Lip Gloss, Glamour) has
  been in `go.mod` since T4/T5, not "with the first UI ticket"
  (Loomux #2741).
