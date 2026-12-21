# Release and rollback: unknown-frontmatter bridge

Operator reference for the two-stage rollout of `watcher_rules` and `terminal_changed_at`
([design](../design/actionable-lifecycle-and-watch-subscriptions.md)).

## Stage 1: bridge release

- Ships the ticket Markdown writer that preserves unknown top-level frontmatter keys and their original
  YAML values across ordinary rewrites (create, comment, ack, update, move, slug rename, merge).
- Known fields keep validation and canonical serialization. Preserved keys are never authoritative and
  never appear in JSON or HTTP output.
- The bridge binary emits **no** `watcher_rules`, no `terminal_changed_at`, and exposes no
  `watch_on`, `unwatch_on`, or `all_events` behavior. It is built with `-tags bridge_only`, which compiles
  the `bridge_only` file split (`internal/model`, `internal/cli`, `internal/server`, `internal/hub`) and
  omits the feature fields and flags.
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
- Feature-release path (default, `bridge_only` false): the writer-floor feature gate is fail-closed. The
  `goreleaser` job runs `go run ./tools/writer-gate -feature` with the default build (no build tags), and a
  failing gate publishes nothing. The feature release exits non-zero while any admitted writer lacks the
  bridge capability.

## Build and verification contract: `-tags bridge_only`

A `bridge_only` release builds and verifies the bridge binary, not the default binary, on every
publication surface:

| Surface | Bridge-only build |
| --- | --- |
| Eligibility (`release-request.yml`, `release.yml`) | `scripts/verify-bridge-only.sh <sha>` runs before tagging and before publication. |
| Pre-tag build (`release-request.yml` `prepare-target`) | `go build -tags bridge_only` and `GOFLAGS=-tags=bridge_only` for `tools/build-wheels`. |
| GitHub Releases (`release.yml` `goreleaser`) | `GOFLAGS=-tags=bridge_only` is passed to GoReleaser. |
| Homebrew (`release.yml` `update-homebrew`) | The formula's `go build` passes `"-tags=bridge_only"`. |
| PyPI wheels (`publish.yml`, dispatched with `bridge_only=true`) | `GOFLAGS=-tags=bridge_only` for `tools/build-wheels`. |
| Source builds | `just build-bridge` builds `./flapboard-bridge` with `-tags bridge_only`. |

`scripts/verify-bridge-only.sh <sha>` (exit 0 = verified, 1 = refused, 2 = malformed SHA):

- requires `<sha>` to be listed in `config/release/bridge-only-revisions.txt` (read from the trusted workflow
  commit; an empty or unlisted list is refused);
- archives `<sha>` and runs `go list -tags bridge_only` over `./internal/...` and `./cmd/...`, refusing if any
  compiled non-test file mentions `watch_on`, `watch-on`, `unwatch_on`, `unwatch-on`, `all_events`,
  `all-events`, `watcher_rules`, or `terminal_changed_at`;
- builds `./cmd/flapboard` with `-tags bridge_only` and refuses if `watch --help` shows `--watch-on`,
  `--unwatch-on`, or `--all-events`, or if `watch --all-events` is accepted.

Verified revisions: `8863e3b602e1c91cab99577b98c4d94bd8014082` (`bridge-only-build-and-skew`) is listed.
`fd1a287c1bb448aef01211119a9bd0cb866708b6` is not listed and is refused. The regression cases are run by
`sh scripts/verify-bridge-only_test.sh` (part of `just lint-ci`).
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

`internal/store/skew_fixture_test.go` builds historical binaries from `git archive` into temporary
directories and runs them only against disposable stores. The frontmatter is raw YAML a newer binary would
write, with no decoder mock and no feature model.

Pre-bridge boundaries (the rollback targets a deployed operator can reach):

- `68d8961` (`v0.1.0`, the immediately pre-bridge shipped release) drops `watcher_rules`,
  `terminal_changed_at`, and `future_scalar` on the first ordinary rewrite (`comment`). No release was cut
  between `v0.1.0` and the bridge. It predates `merge`, so it runs five ordinary rewrites.
- `64260b8` (`e36c4b3^`, the last pre-feature commit on `main` before unreleased `al-model` landed) drops
  the same three keys on the first `comment` and runs all six ordinary rewrites.

Both are tested by `TestPreBridgeWriterDropsFeatureFrontmatter`, with subtests
`last_released_v0.1.0` and `last_pre_feature_main_64260b8`.

Unreleased trunk (secondary evidence, not a shipped boundary):

- `1bb8b61` (`fd1a287^`) sits atop unreleased `al-model` (`e36c4b3`), so it already models
  `watcher_rules` and `terminal_changed_at` and does not lose them. It still drops the unknown key
  `future_scalar` on the first `comment`, which `fd1a287` fixes. Test:
  `TestUnreleasedPostModelParentDropsUnknownFrontmatter`.

The bridge binary, built with `-tags bridge_only`, preserves all three keys with their original values
through comment, ack, update, slug rename, move, and merge, and exposes no `watch_on`, `unwatch_on`, or
`all_events` behavior. Test: `TestBridgeWriterPreservesFeatureFrontmatterAcrossSkew`.

## Rollback rule

- Before either new field has been written to any ticket, a rollback to a pre-bridge binary is safe.
- After either field is present, **roll back only to the bridge release**. Never run a saved pre-bridge
  writer (`v0.1.0` or `64260b8`): it silently drops `watcher_rules`, `terminal_changed_at`, and any other
  unknown frontmatter on the first rewrite. `TestPreBridgeWriterDropsFeatureFrontmatter` reproduces this
  loss.
