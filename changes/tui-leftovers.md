### Added

- On start the list asks the server's `GET /version`; a server whose
  `api_version` isn't the one this client speaks gets a persistent,
  non-fatal warning under the header, on the list and in a conversation.

### Fixed

- `loomux open ID` opens a conversation outside the newest 100,
  fetching it directly, instead of saying it isn't in the list; a slow
  fetch no longer replaces a conversation opened while it was out.
