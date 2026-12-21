# Release and rollback: unknown-frontmatter bridge

Operator reference for the two-stage rollout of `watcher_rules` and `terminal_changed_at`
([design](../design/actionable-lifecycle-and-watch-subscriptions.md)).

## Stage 1: bridge release

- Ships the ticket Markdown writer that preserves unknown top-level frontmatter keys and their original
  YAML values across ordinary rewrites (create, comment, ack, update, move, slug rename, merge).
- Known fields keep validation and canonical serialization. Preserved keys are never authoritative and
  never appear in JSON or HTTP output.
- The bridge binary emits **no** `watcher_rules`, no `terminal_changed_at`, and exposes no
  `watch_on`, `unwatch_on`, or `all_events` behavior.
- Verify with `go test -race ./internal/store -run 'UnknownFrontmatter|BridgeWriter|PreBridge'`.

## Gate: writer inventory

The gate is enforced on the feature-release path, fail-closed:

- The `goreleaser` job in `.github/workflows/release.yml` runs `go run ./tools/writer-gate -feature`
  before publication by default, so a failing gate publishes nothing.
- The bridge-only release sets the `bridge_only` input to `true`, on `release-request.yml` (which then
  dispatches `release.yml` with the same input) or directly on `release.yml`. That path does not need
  post-upgrade deployment evidence, but it is bound to a verified revision:
  - `scripts/verify-bridge-only.sh` (run by the `eligibility` job from the trusted `main` checkout) refuses
    unless the release SHA is listed in `config/release/bridge-only-revisions.txt` **and** its tree exposes
    no `watch_on`, `unwatch_on`, `all_events`, or `all-events` in non-test Go under `internal/` or `cmd/`.
  - A feature-bearing tag therefore cannot publish through `bridge_only`, even if its SHA is listed. The
    regression check is `sh scripts/verify-bridge-only_test.sh`, run by `just lint-ci`.
  - The `goreleaser` job runs only the inventory shape check (`go run ./tools/writer-gate`) on that path.
- The revision list is empty until an owner records a verified bridge-only revision. While it is empty,
  every `bridge_only` release is refused. Adding a revision is an owner decision: its SHA must be the
  bridge code without the feature exposure.
- `just writer-gate` runs the feature check by hand.


`config/release/ticket-writers.json` lists every admitted ticket.md writer (hub daemon, workspace packs).
Each admitted writer must carry a `deployed` observation recorded by an operator from the binary that is
actually running: `version`, `observed_capability` (must equal `bridge_capability`), and `observed_at`
(RFC 3339). The source-declared `capability` alone is never accepted as proof. Before enabling the feature, run:

```console
go run ./tools/writer-gate -feature
```

- Exit 0: every admitted writer has fresh (at most 14 days old, not future-dated) deployed evidence of the
  bridge capability; the feature release may proceed.
- Exit 1: an admitted writer has no deployed evidence, stale or future evidence, a mismatched capability,
  or a missing version. The feature release is refused and stderr names each writer with its reason.
- Exit 2: malformed inventory (empty writer list, unknown field, duplicate or missing capability).

Without `-feature` the command checks only the inventory shape and exits 0 when it is well formed; that is
the bridge-release check and does not require deployed evidence. The bridge release therefore remains
available before the fleet is upgraded. Operators must update the inventory from the deployed fleet; the gate
can only check what is recorded there. The committed inventory has no deployed observations, so the feature
gate refuses it until they are recorded.

## Skew evidence

`internal/store/skew_fixture_test.go` builds the historical binaries from `git archive` into temporary
directories and runs them on a disposable store only:

- `e36c4b3` (immediate pre-bridge base) drops the unknown key `future_scalar` on the first comment.
  It round-trips the typed `watcher_rules` and `terminal_changed_at` fields it already models.
- `64260b8` (model-less predecessor) drops `watcher_rules` and `terminal_changed_at` on the first comment.
- The bridge binary preserves all three keys with their original values through comment, ack, update,
  slug rename, move, and merge.

## Rollback rule

- Before either new field has been written to any ticket, a rollback to a pre-bridge binary is safe.
- After either field is present, **roll back only to the bridge release**. Never run a saved pre-bridge
  writer: it silently drops unknown frontmatter on rewrite, which destroys `watcher_rules` and
  `terminal_changed_at`. The skew fixture (`TestPreBridgeWriterDropsUnknownFrontmatter`) reproduces this loss.
