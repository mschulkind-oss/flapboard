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

Verified revisions: `e7483f511ba05ad15be98e49d0365db4f0b55144` (`yaml-merge-key-preservation`, the landed fix)
is listed and supersedes the pre-fix `8863e3b602e1c91cab99577b98c4d94bd8014082`. `fd1a287c1bb448aef01211119a9bd0cb866708b6`
and the pre-fix SHA are not listed and are refused. The regression cases are run by
`sh scripts/verify-bridge-only_test.sh` (part of `just lint-ci`).
- The revision list is empty until an owner records a verified bridge-only revision. While it is empty,
  every `bridge_only` release is refused. Adding a revision is an owner decision: its SHA must be the
  bridge code without the feature exposure.
- `just writer-gate` runs the feature check by hand.


`config/release/ticket-writers.json` is the fleet inventory. It has five parts:

- `required_kinds`: deployment classes that each need at least one admitted deployment. `hub-daemon` and
  `workspace-pack` are always required, hard-enforced in code; the file may add kinds but cannot drop them.
- `fleet_enumeration`: `source`, `enumerated_at` (RFC 3339), and `complete`. It attests that the live host
  and workspace-pack fleet was enumerated completely.
- `permitted_deployments`: one entry per concrete permitted deployment, with `id`, `kind`, `admitted`,
  `target`, `capability`, and `evidence`. A `target` must name one deployment. Aggregate or collapsed targets
  (`*`, `all`, `fleet`, `workspace-fleet`, `flapboard-cli`) are malformed. A retired deployment stays listed
  with `admitted: false` and does not count toward coverage or the minimum.
- `observations`: per-deployment runtime observations, one per admitted deployment, with `deployment_id`,
  `version` (semver), `observed_capability`, and `observed_at` (RFC 3339), recorded from the binary that is
  actually running. The source-declared capability alone is never accepted as proof.
- `bridge_min_version` (optional semver floor for the fleet minimum).

Gate:

- `go run ./tools/writer-gate` (bare; the `bridge_only` path) checks schema integrity only. It exits 2 on
  malformed JSON, unknown fields, duplicate deployment IDs or observations, a missing `bridge_capability`,
  empty `required_kinds`, a collapsed or empty target, a `complete: true` enumeration with no permitted
  deployments, or an unparseable timestamp. Otherwise it exits 0, including for the checked-in unobserved
  inventory.
- `go run ./tools/writer-gate -feature` exits 1 and names every violation unless all of these hold:
  1. `fleet_enumeration` is `complete: true`, `source` is non-empty, and `enumerated_at` is within `-max-age`
     (default 14 days) and not future-dated.
  2. Every mandatory and declared required kind has at least one admitted permitted deployment.
  3. Every admitted deployment has exactly one observation with a valid semver `version`,
     `observed_capability` equal to `bridge_capability`, and a fresh, non-future `observed_at`.
  4. No observation references an uncatalogued `deployment_id`.
  5. The fleet minimum writer is bridge-or-newer and at least `bridge_min_version` when set.
- `-permitted <roster.json>` cross-checks an independently exported roster,
  `{"deployments": [{"id": ..., "kind": ..., "admitted": ...}]}`. Under `-feature`, a roster deployment that is
  missing from `permitted_deployments` or differs in kind or `admitted` is a violation. So is an admitted
  deployment that the roster omits, and an admitted roster entry without a fresh observation. A malformed
  roster exits 2.

Fleet minimum writer under skew: the gate ranks admitted deployments with an observation first by capability
tier (a non-bridge observed capability sorts below `bridge_capability`), then by semantic version (major,
minor, patch; a prerelease sorts below its release; build metadata is ignored). It prints the result as
`fleet minimum writer: <id> ...`. A single pre-bridge workspace pack therefore sets the minimum and blocks
`-feature`, even when every other writer is bridge-or-newer.

Operators must record the enumeration, the permitted deployments, and the observations from the deployed
fleet; the gate can only check what is recorded. The committed inventory records no enumeration and no
permitted deployments, so `-feature` refuses it with exit 1, naming the incomplete `fleet_enumeration` and the
missing `hub-daemon` and `workspace-pack` classes.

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
