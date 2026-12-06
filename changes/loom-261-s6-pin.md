### Changed

- The client is built and tested against server v0.4.3, which makes the
  list rows' `held_by` and `pending_confirmation_id` and the tasks'
  `hold` (S6) part of `client/testdata/uses.txt`, so the contract tests
  cover them (LOOM-261).
