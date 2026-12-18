# Roadmap and charter sharing

This guide covers how a hub administrator and a project owner share a project's charter and roadmap with audiences: the `sharing.yaml` file, the charter and roadmap commands, the owner publish and approval workflow, verification and refresh, the owner listing, and how to roll back to a pre-`tg-5` hub.

Design sources: [Charters, repositories and approved audience versions](../design/scoped-docs-and-roadmaps.md#charters-repositories-and-approved-audience-versions) (D8) and the [tg-5 split](../design/ticket-dependency-graphs-plan.md#task-tg-5-serve-independent-charters-and-approved-roadmap-versions).

## 1. `sharing.yaml`

Sharing settings live in a separate file, `<store>/<project>/sharing.yaml`, beside `project.yaml`. The hub administrator edits it by hand, because changing it changes disclosure. Flapboard never writes this file: project updates (`PATCH /v1/projects/{slug}`) and adoption all leave it untouched.

```yaml
# <store>/<project>/sharing.yaml
repositories:                         # optional related repositories (provenance only)
  - github.com/acme/app-infra
roadmap_source: github.com/acme/app   # optional; must be one of the effective repositories
charter:
  visibility: peers                   # public | peers | private; omitted = private
  audience: [ops]                     # optional audience tags, same matching as doc rules
roadmap_audiences:                    # ordered; first match wins
  - name: family                      # slug [a-z0-9][a-z0-9_-]*, unique per project
    principals: ["human:hayley", "bridge:family"]
    maintainer_updates: false         # default false: every new version needs human approval
```

Key rules:

- **Missing file:** no charter, no audiences, and `repo` is the only repository. Existing projects behave as they do today.
- **Unparseable file** (YAML error or wrong type): the owner listing reports `sharing_errors` and the project's `rollback_ready` is `false`. The planned fail-closed view (public-only for non-owners) takes effect with tg-5e; see section 4.
- **Effective repositories:** `repo` (when set) followed by `repositories`, de-duplicated.
- **Effective roadmap source:** `roadmap_source` when it names an effective repository; otherwise `repo` when `roadmap_source` is empty; otherwise the only entry when exactly one repository exists; otherwise none. A non-empty `roadmap_source` that names no effective repository is reported as `roadmap_source_invalid`. It never falls back to `repo`.
- **Two audience fields:** `charter.audience` lists audience *tags* (as doc frontmatter does). `roadmap_audiences[].principals` lists principal *selectors* (`*`, `human:<name>`, `bridge:<name>`, `<kind>:*`, `project:<slug>`, `boundary:<b>`, `binding:<project>:<role>`, `role:<role>`).
- **Malformed audience:** a bad or duplicate `name` still matches its `principals` but is never servable. An entry with empty `principals` matches nobody. Both appear under `audience_errors` in the owner listing. The audience-based read effect of these errors is part of tg-5e (see section 4).

## 2. Charter: publish and read

The charter is a Markdown file, `docs/charter.md` by default. Its first heading is the title.

```sh
flapboard charter publish --project <slug> [--root .] [--file docs/charter.md] [--repo <repo>] [--revision <rev>]
flapboard charter show <slug> [--json]
```

- `charter publish` calls `PUT /v1/projects/{slug}/charter` with `{"title": "...", "body": "...", "source_repo": "...", "source_revision": "..."}`. `source_repo` and `source_revision` are optional provenance. An identical charter is a no-op (`"no_op": true`). The response is `{"project", "content_hash", "published_at", "no_op"}`.
- A charter with a NUL character in its title, or an empty body, is refused with `400 invalid_charter`.
- The payload has no visibility. Disclosure comes only from `charter.visibility` and `charter.audience` in `sharing.yaml`, so publishing never widens disclosure and needs no approval.
- `charter show` calls `GET /v1/projects/{slug}/charter` and returns only the charter (`title`, `body`, `content_hash`, `published_at`, and provenance). It never includes repositories, keywords, metadata or roadmap data. Reading a charter does not make the project appear in listings, search or counts. Callers that the charter's policy does not allow get the same `404` as a missing charter.

## 3. Roadmap source and provenance

The source roadmap is published with `flapboard roadmap sync`. Two optional flags record where it came from:

```sh
flapboard roadmap sync --project <slug> [--root .] [--file docs/roadmap.md] [--repo <owner/name>] [--revision <rev>]
```

API: `POST /v1/projects/{slug}/roadmap/sync` with the snapshot body `{"entries": [...], "source_repo": "...", "source_revision": "..."}`. `entries` has the shape `roadmap sync` sends (see `model.RoadmapEntry`). `source_repo` and `source_revision` are omitted unless given.

- `--repo` and `--revision` are sent only when given. Git is never required.
- Provenance is recorded but excluded from `content_hash`, so a new revision with unchanged entries is still a no-op.
- When `--repo` is given, the hub checks it against the effective roadmap source. A non-empty raw `source_repo` is always checked, so a whitespace-only value is refused. A mismatch returns `409 roadmap_source_mismatch` and changes nothing. The CLI then prints the remedy: `--repo` must match the effective roadmap source reported by `flapboard roadmap-version list <project>` (which comes from `roadmap_source` in `sharing.yaml`, the project's `repo`, or the sole repository listed in `sharing.yaml`).
- Without `--repo`, a sync is accepted exactly as before, whatever the project's repository settings.

## 4. Publish, approval, verification and refresh

Publishing, the owner listing and verification are owner-only. Every command in the table below except `request-refresh` needs an owner principal for the project; any other caller gets `403 forbidden`.

| Step | Command | API | Who may call |
| :--- | :--- | :--- | :--- |
| Owner listing | `flapboard roadmap-version list <project> [--json]` | `GET /v1/projects/{slug}/roadmap/versions` | owner |
| Publish an audience version | `flapboard roadmap-version publish --project <slug> --audience <name> --file docs/roadmap.md [--root .] [--repo <repo>] [--revision <rev>]` | `POST /v1/projects/{slug}/roadmap/versions/{audience}` | owner |
| Request refresh | `flapboard roadmap-version request-refresh --project <slug> --audience <name>` | `POST …/versions/{audience}/refresh` | owner, or a principal matching that audience |
| Record verification | `flapboard roadmap-version verify --project <slug> [--audience <name> --hash <approved content_hash>] --status verified\|failed [--reason <text>]` | `POST /v1/projects/{slug}/roadmap/verification` | owner |

**Publish request (API).** `POST /v1/projects/{slug}/roadmap/versions/{audience}` takes the same snapshot body as sync: `{"entries": [...], "source_repo": "...", "source_revision": "..."}`. The CLI parses the file with the `roadmap sync` parser before sending it. The response is `{"project", "audience", "content_hash", "no_op", "pending", "approved", "approval_url"}`. `approval_url` is present while the version is pending. It points at the project's Web roadmap page with an `#audience-<name>` anchor.

**Publish and approval.** Unless the audience has `maintainer_updates: true`, a publish is recorded as pending and is not served to anyone. With `maintainer_updates: true`, an owner publish is approved immediately (`"approved": true`, basis `maintainer_updates`), and any older pending version is removed. A pending version is approved only by the host administrator through the Web approval route (`POST /ui/roadmap/{slug}/versions/{audience}/approve`). **That route, its Web controls, and the approval-time `stale_version` check ship with tg-5f, which is not in this build.** Until tg-5f lands, a pending version stays pending and no CLI or `/v1` route can approve it. Once tg-5f is deployed, the operator approval workflow is:

1. Open the `approval_url` returned by `roadmap-version publish` in a host-administrator browser session.
2. Review the pending version's content and submit the approval form to promote it to the audience's approved version.
3. If another pending version replaced it while the page was open, the form returns `409 stale_version`; reload the page, review the replacement version, and approve it if acceptable.

**Reading the roadmap (`GET /v1/projects/{slug}/roadmap`, `/projects/{slug}/roadmap` on the Web).** In this build the roadmap read is unchanged: each caller gets the per-entry policy-filtered source view, and entries the caller's policy does not allow are dropped. The audience-selected view is **not yet shipped**. It arrives with tg-5e, which selects one view per request. The planned behavior is that an owner sees the source roadmap, the first matching audience (in `sharing.yaml` order) receives policy-readable public source entries **plus** that audience's approved version when it can be served (and only the policy-readable public source entries otherwise), and an unmatched caller keeps the per-entry view. Public-only fallback is planned for a matched audience with no servable approved version, and for a `sharing.yaml` that cannot be parsed. A version whose own verification failed is also planned to trigger that fallback, so a failed version is never served; the failed version is withheld and only the policy-readable public source entries are returned. Until tg-5e lands, a caller cannot tell from the read whether it received a served audience version or the fallback.

**Verification.** `POST /v1/projects/{slug}/roadmap/verification` takes `{"audience": "<name>", "content_hash": "<approved hash>", "status": "verified|failed", "reason": "..."}`. `audience` and `content_hash` are omitted for the source roadmap. The hub records an audience result only while the hash is still the approved one, and otherwise returns `409 stale_version`. A result for an audience with no approved version returns `409 no_approved_version`. Recording a result never changes the approved or pending versions. Failed-verification fallback on reads follows the tg-5e plan above and is not active in this build.

**Refresh.** `request-refresh` (`POST …/versions/{audience}/refresh`) asks for a new look at one audience's version. The owner may refresh any audience. A non-owner caller may refresh only the first audience in `sharing.yaml` order whose `principals` match it, and only for that audience; for any other audience, or for a caller that matches no audience, the hub returns `404` and records nothing. The hub records the request as a review cause on that audience. The hub runs no scheduler, so the request is only recorded.

## 5. Owner listing

`flapboard roadmap-version list <project> --json` prints the hub's owner listing unchanged, so every field the hub sends is re-emitted, including fields added by newer hubs:

- `repositories`, `roadmap_source` and `roadmap_source_invalid`
- `source_verification`, the verification record for the source roadmap (`null` when none exists)
- `sharing_errors` and `audience_errors`
- per audience: `name`, `principals`, `maintainer_updates`, `pending`, `approved`, `verification`, `review` and `superseded`
- `rollback_ready` and `rollback_uncovered`

Without `--json`, the command prints a short per-audience summary only.

`rollback_ready` is true only when `sharing.yaml` parses and every audience with non-empty `principals` (including malformed ones) has a covering rule. `rollback_uncovered` lists the audience names that lack one.

## 6. Rollback to a pre-`tg-5` hub

A pre-`tg-5` hub ignores `sharing.yaml`. It serves the old per-entry roadmap view and no charter. The file and every record under `snapshots/` survive, and they take effect again on re-upgrade. Editing `docs.rules` is **not** a rollback safeguard, because stored snapshots and sidecar visibility do not change.

An older hub reads only the policy engine, so the rollback needs a policy rule the old engine already enforces. For each audience, add a **covering rule** to `project.yaml` `policy.rules` (or to the hub's `config.yaml` rules). It must have:

- `effect: forbid` (or `deny`)
- `actions` containing `project:discover`, `roadmap:read` and `ticket:read`, or `*`
- `projects` empty or containing the project
- `principals` containing every selector of the audience's `principals` (lowercased and trimmed), or `*`
- every narrowing list empty: `boundaries`, `visibilities`, `audience_tags`, `kinds`, `provenances`, `trusts`, `authors`

Example for the `family` audience above:

```yaml
# <store>/<project>/project.yaml
policy:
  rules:
    - id: rollback-family-roadmap
      effect: forbid
      reason: rollback to pre-tg-5 hub
      actions: [project:discover, roadmap:read, ticket:read]
      projects: [acme-app]
      principals: [human:hayley, bridge:family]
```

This example forbids the three actions the legacy roadmap route needs. It does not list `charter:read`, so a covered principal can still read a charter that its own charter policy allows, while the newer hub runs. A `*` action rule also forbids `charter:read`, and a rule that lists `charter:read` does the same.

Procedure:

1. Run `flapboard roadmap-version list <project> --json` and note `rollback_ready` and `rollback_uncovered`. If `rollback_uncovered` is non-empty, add a covering rule for each audience it names.
2. After adding the rules, re-run `flapboard roadmap-version list <project> --json` on the running `tg-5g` hub. Do not continue until `rollback_ready` is `true` and `rollback_uncovered` is empty. A mistyped or ineffective rule leaves the legacy view exposed, so this check is required.
3. Only then roll back the hub binary. A pre-`tg-5` hub serves no charter at all, so covered and uncovered readers alike lose charter access. Audience members also lose discovery, public entries and their approved version.
4. Keep the rules in place while the older hub runs. Do not delete `sharing.yaml` or the `snapshots/` records.
5. To re-upgrade, install the `tg-5` hub again, then remove the covering rules. Audiences and the charter take effect again.

While the rules are present and the newer hub is running, the new hub enforces them as well. Covered audience members then get no roadmap data at all (no discovery, no roadmap reads, no ticket reads), which is stricter than the audience view. Their charter access follows the charter's own policy, as described above.
