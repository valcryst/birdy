# Captured federation payloads

These files are real `GET /api/dashboard` and `GET /api/events?limit=8`
responses, captured on 2026-12-03 from a Birdy v0.7.1 instance (`e8e82aa`) on
BIRD 2.17.1 and from a Birdy build running `--bird-mode=3` on BIRD 3.3.4.

Both were read with a read-only instance token. The events fixture therefore
carries no `actor`, and the top-level `readOnly`/`hasMore` fields are part of
the response. Tests only consume the `events` array, as the federation client
does.

Do not edit the captures to make a test pass. Recapture them from the two
targets and review the diff.
