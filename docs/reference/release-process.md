---
status: current
stage: CURRENT
tags: [release, ci, gates]
---

# Release process: the exact-commit pre-tag release gate

`just release` submits the current clean, full `HEAD` commit SHA to `release-request.yml` on `main`. It never creates a local tag or substitutes a newer commit on `main`. It takes no version argument: it reads the newest dated `## [X.Y.Z] - YYYY-MM-DD` heading in `CHANGELOG.md`, prints the version it chose, and dispatches the release request.

The release tag `vX.Y.Z` does not point at that SHA (call it `S`) itself. CI tags a **tag-only commit** `T`: a commit whose only parent is `S` and whose tree is `S`'s tree plus the built web bundle under `web/dist/`. `T` is reachable only from the tag; no branch ref moves. That way `go install …@vX.Y.Z`, GoReleaser, the Homebrew source tarball and the wheels all embed the bundle without needing Node. Design: [§2.5](../design/vite-react-storybook-web-ui.md#25-release-tags-carry-the-bundle), [D-FE5](../design/vite-react-storybook-web-ui.md#4-decision-ledger).

## The tag-shape predicate

Every check that a release tag belongs to `S` runs `scripts/release-tag-matches.sh <tag-or-ref> <S>`. It passes when the tagged commit `T` has exactly one parent, that parent is `S`, and `git diff --name-only S T` is non-empty and lists only paths under `web/dist/`. It also passes when `T` is `S` itself, which only a tag created before tags carried the bundle can be; a fresh tag is always a tag-only commit. Everything else refuses: another parent, a merge or root commit, a change outside `web/dist/`, or an empty diff. `scripts/release-tag-matches_test.sh` pins these rules and runs in `just check-ci`.

## Preparing a release

1. Write the release notes in `CHANGELOG.md` under `## [Unreleased]`, or rename `## [Unreleased]` to `## [X.Y.Z] - YYYY-MM-DD` (UTC date, with an empty `## [Unreleased]` section above it).
2. Commit and push to `origin/main` after `just check-ci` passes.
3. Run `just release` with no arguments from a clean checkout on `main`.

## What `just release` refuses

Each refusal prints the exact step that fixes it before any workflow is dispatched:

| Refused | Next step it names |
| :--- | :--- |
| A version argument | Run `just release` with none; the message names the version `CHANGELOG.md` gives |
| No dated section (with notes under `[Unreleased]`) | Rename `## [Unreleased]` to `## [X.Y.Z] - <today>` and commit |
| A newest dated version that is not `X.Y.Z` or `X.Y.Z-pre` | Fix the heading and commit |
| A newest dated section dated after today (UTC) | Set the date to the release day and commit |
| A dirty tree, or a `HEAD` not contained in `origin/main` | Commit, or push this exact commit |
| The version already tagged at a commit the tag-shape predicate rejects for `HEAD`, with notes under `[Unreleased]` | Rename `[Unreleased]` for the next version and commit |
| The version already tagged at a commit the tag-shape predicate rejects for `HEAD`, and nothing under `[Unreleased]` | Nothing new to release |
| A section rejected by `scripts/changelog-section.sh` | Write the section prose and commit |

When `origin` already has `vX.Y.Z`, `just release` fetches `refs/tags/vX.Y.Z` read-only (`git fetch --no-tags`, into `FETCH_HEAD` only, so no local tag is created) and checks it with the tag-shape predicate against `HEAD`. A tag that is `HEAD` or its tag-only commit passes: `just release` dispatches `release-request.yml` again with `sha=HEAD`, which reaches the tag-only resume path below. This is how you retry after publication failed once the tag was pushed.

## Capability boundaries and CI proof

1. **`eligibility` (`release-request.yml`):** Validates that the workflow runs from `main`, checks `origin/main` ancestry and tag state, and runs `tools/release-gate --dispatch-on-missing`. If no `push` run of `ci.yml` exists for that exact SHA (or a newer push cancelled it), `release-gate` dispatches `ci.yml` once with `sha` in a non-cancelling `CI-release-<sha>` concurrency group and waits for `Linux (check-ci)` and `macOS (build & test)` to pass. A failed CI run is never retried.
   An existing tag must be annotated and pass the tag-shape predicate against the frozen SHA.
2. **`prepare-target` (`contents: read`):** Checks out the frozen SHA without publication credentials, runs `npm ci` and `just web-sync`, refuses when `web/dist/index.html` is absent, and uploads `web/dist/` as the `web-dist` artifact. npm install scripts never run in a job that holds publication credentials. It also verifies `CHANGELOG.md` matches the requested version and that `go build` compiles cleanly against the bundle.
3. **`tag-and-release`:** Refuses reruns (`GITHUB_RUN_ATTEMPT != 1`) and re-verifies CI proof and `origin/main` ancestry. If the tag is absent, it downloads `web-dist` (refusing when it has no `index.html`), seeds a scratch index (`GIT_INDEX_FILE` pointed at a temporary file) from the frozen SHA's tree, adds `web/dist/`, creates `T` with `git commit-tree -p <frozen SHA>`, creates the immutable annotated tag `vX.Y.Z` at `T`, and pushes only the tag. If the tag already exists, it resumes only when the tag passes the tag-shape predicate. Then it dispatches `release.yml` with `sha` still set to the frozen SHA.
4. **`release.yml`:** Verifies the tag passes the tag-shape predicate for the requested SHA (running the predicate from the trusted `main` workflow commit), reads `CHANGELOG.md` from the requested SHA, extracts the release notes with `scripts/changelog-section.sh`, runs GoReleaser, and updates `Formula/flapboard.rb` in `mschulkind-oss/homebrew-tap`. `publish.yml` makes the same tag-shape check before building the PyPI wheels.

If the bundle build fails, `prepare-target` fails and the run creates no tag and no release.

## Read-only inspection after a failure

Never delete or move a tag or run `gh run rerun --failed` after tag creation. Inspect state read-only with:

```console
git ls-remote origin refs/tags/vVERSION 'refs/tags/vVERSION^{}'
gh run list --repo mschulkind-oss/flapboard --workflow release-request.yml --limit 20
gh run list --repo mschulkind-oss/flapboard --workflow release.yml --limit 20
gh run view RUN_ID --repo mschulkind-oss/flapboard
gh release view vVERSION --repo mschulkind-oss/flapboard
```
