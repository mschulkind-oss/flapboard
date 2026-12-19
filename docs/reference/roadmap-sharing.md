# Roadmap and charter sharing

This guide covers how a hub administrator and a project owner share a project's charter and roadmap with audiences: the `sharing.yaml` file, the charter and roadmap commands, the owner publish and approval workflow, verification and refresh, the owner listing, how to roll back to a pre-`tg-5` hub, and public roadmap retrieval with its rollback to a pre-`tg-6` hub.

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
- **Unparseable file** (YAML error or wrong type): the owner listing reports `sharing_errors` and the project's `rollback_ready` is `false`. Every non-owner caller then gets an `unavailable` roadmap view (section 4). Owners are unaffected.
- **Effective repositories:** `repo` (when set) followed by `repositories`, de-duplicated.
- **Effective roadmap source:** `roadmap_source` when it names an effective repository; otherwise `repo` when `roadmap_source` is empty; otherwise the only entry when exactly one repository exists; otherwise none. A non-empty `roadmap_source` that names no effective repository is reported as `roadmap_source_invalid`. It never falls back to `repo`.
- **Two audience fields:** `charter.audience` lists audience *tags* (as doc frontmatter does). `roadmap_audiences[].principals` lists principal *selectors* (`*`, `human:<name>`, `bridge:<name>`, `<kind>:*`, `project:<slug>`, `boundary:<b>`, `binding:<project>:<role>`, `role:<role>`).
- **Malformed audience:** a bad or duplicate `name` still matches its `principals` for the caller, but that audience is never servable. A matched caller then gets an `unavailable` view (section 4). An entry with empty `principals` matches nobody. Both malformed kinds appear under `audience_errors` in the owner listing.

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

**Publish and approval.** Unless the audience has `maintainer_updates: true`, a publish is recorded as pending and is not served to anyone. With `maintainer_updates: true`, an owner publish is approved immediately (`"approved": true`, basis `maintainer_updates`), and any older pending version is removed. A pending version is approved only through the Web approval route `POST /ui/roadmap/{slug}/versions/{audience}/approve`. Only a host-administrator session reaches that route, and it records the approver as `human:browser`. The form submits the pending `content_hash`. Operator workflow:

1. Open the `approval_url` returned by `roadmap-version publish` in a host-administrator browser session.
2. Review the pending version's content and submit the approval to promote it to the audience's approved version.
3. If another pending version replaced it while the page was open, the route returns `409 stale_version` and leaves the pending version in place. Reload the page, review the replacement version, and approve it if acceptable.

**Reading the roadmap (`GET /v1/projects/{slug}/roadmap`, `/projects/{slug}/roadmap` on the Web).** For each request the hub selects exactly one view.

- **Source view.** An owner principal, and any caller that matches no `roadmap_audiences` principal, gets the source roadmap. Each entry is filtered by policy, and public entries are withdrawn as section 7 describes. The response has no `view` object. `content_hash` and `synced_at` describe the source snapshot. When withdrawn public content leaves no readable entry, a non-owner gets an empty `content_hash` and a zero `synced_at`.
- **Audience view.** A non-owner caller gets the audience view of the first audience in `sharing.yaml` order whose `principals` match it. If `sharing.yaml` cannot be parsed, every non-owner gets an unavailable view with no `audience` field. A matched duplicate or invalid audience name also gets an unavailable view.

An audience view response carries a `view` object: `kind: "audience"`, `state`, and, for a matched audience, `audience` (the audience name). Its `state` is one of:

- `served`: the audience has an approved version that is servable. Its approval hash equals its publication hash, and no failed verification is bound to that hash. The entries are the caller's policy-readable public source entries plus the approved version's entries. The `view` object also carries `publication: {content_hash, published_at}`, `approval: {approved_at}`, and, when a verification record exists for that hash, `verification: {status, verified_at}`. These three fields appear only when `state` is `served`.
- `unavailable`: `sharing.yaml` cannot be parsed, the matched audience name is duplicated or invalid, or no servable approved version exists. The entries are the policy-readable public source entries only. No version is served, and no publication, approval or verification fields appear.
- `verification_failed`: the verification record for the approved hash has status `failed`. The version is withheld, and the entries are the policy-readable public source entries only. The publication, approval and verification fields do not appear.

On an audience view, each source entry has its `synced_at` cleared. Each approved-version entry carries the version's publication time as `synced_at`, and the top-level `synced_at` is that time when `state` is `served`, and zero otherwise. Ticket links to tickets the caller cannot read are dropped. `source_verification`, when present, carries only `status` and `verified_at` (section 7).

**Verification.** `POST /v1/projects/{slug}/roadmap/verification` takes `{"audience": "<name>", "content_hash": "<approved hash>", "status": "verified|failed", "reason": "..."}`. `audience` and `content_hash` are omitted for the source roadmap. The hub records an audience result only while the hash is still the approved one, and otherwise returns `409 stale_version`. A result for an audience with no approved version returns `409 no_approved_version`. Recording a result never changes the approved or pending versions. A `failed` result for the approved hash withholds that version from reads, as described above under `verification_failed`.

**Refresh.** `request-refresh` (`POST …/versions/{audience}/refresh`) asks for a new look at one audience's version. The owner may refresh any audience. A non-owner caller may refresh only the first audience in `sharing.yaml` order whose `principals` match it, and only for that audience; for any other audience, or for a caller that matches no audience, the hub returns `404` and records nothing. The hub records the request as a review cause on that audience. The hub runs no scheduler, so the request is only recorded.

## 5. Owner listing

`flapboard roadmap-version list <project> --json` prints the hub's owner listing unchanged, so every field the hub sends is re-emitted, including fields added by newer hubs:

- `repositories`, `roadmap_source` and `roadmap_source_invalid`
- `source_verification`, the verification record for the source roadmap (`null` when none exists)
- `sharing_errors` and `audience_errors`
- per audience: `name`, `principals`, `maintainer_updates`, `pending`, `approved`, `verification`, `review` and `superseded`
- `rollback_ready` and `rollback_uncovered`

Without `--json`, the command prints a short per-audience summary only.

`rollback_ready` is true only when `sharing.yaml` parses and every audience with non-empty `principals` (including malformed ones) has a covering rule. `rollback_uncovered` lists the audience names that lack one. Both fields check only the principals listed in `roadmap_audiences`. They do not check public-roadmap readers (section 7), so `rollback_ready: true` does not show that the older hub withholds public roadmap content from every non-owner.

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

This rule covers only the audience's principals. Non-owner readers outside `roadmap_audiences` (for example peers or `*` readers of a public project) are not covered by it. Section 7 describes how to cover them before a rollback to a pre-`tg-6` hub.

Procedure:

1. Run `flapboard roadmap-version list <project> --json` and note `rollback_ready` and `rollback_uncovered`. If `rollback_uncovered` is non-empty, add a covering rule for each audience it names.
2. After adding the rules, re-run `flapboard roadmap-version list <project> --json` on the running `tg-5g` hub. Do not continue until `rollback_ready` is `true` and `rollback_uncovered` is empty. A mistyped or ineffective rule leaves the legacy view exposed, so this check is required. Passing it does not prove coverage of readers outside `roadmap_audiences`.
3. Only then roll back the hub binary. A pre-`tg-5` hub serves no charter at all, so covered and uncovered readers alike lose charter access. Audience members also lose discovery, public entries and their approved version.
4. Keep the rules in place while the older hub runs. Do not delete `sharing.yaml` or the `snapshots/` records.
5. To re-upgrade, install the `tg-5` hub again, then remove the covering rules. Audiences and the charter take effect again.

While the rules are present and the newer hub is running, the new hub enforces them as well. Covered audience members then get no roadmap data at all (no discovery, no roadmap reads, no ticket reads), which is stricter than the audience view. Their charter access follows the charter's own policy, as described above.

## 7. Public roadmap retrieval

A project may publish its roadmap from a public GitHub source. The hub then retrieves it without a checkout, verifies the exact snapshot it serves, and withdraws it from non-owners whenever that verification does not hold. Retrieval is off by default.

### Enablement

Add a `public_roadmap` block to `<store>/<project>/sharing.yaml`:

```yaml
# <store>/<project>/sharing.yaml
roadmap_source: github.com/acme/app   # a public GitHub repository, valid per section 3
public_roadmap:
  enabled: true                       # opt in to public roadmap handling
  retrieve: true                      # allow unauthenticated hub retrieval
  path: docs/roadmap.md               # optional; defaults to project docs.roadmap, then docs/roadmap.md
  ref: main                           # optional; defaults to the project's default_branch
```

Prerequisites:

- `public_roadmap.enabled: true` and `public_roadmap.retrieve: true`. Retrieve without enabled is reported as an invalid setting.
- A valid public GitHub `roadmap_source`, or `project.yaml` `repo` when `roadmap_source` is empty.
- A valid repository-relative `path`.

`project.yaml` visibility and compartment or policy rules still decide who may discover and read the project. They do not gate retrieval or verification.

Retrieval happens in two ways: during ordinary sync (the GitHub syncer polls and retrieves public roadmaps on its timer), and on demand:

```sh
flapboard roadmap sync --project acme-app --retrieve
```

`--retrieve` reads nothing from the local checkout. It cannot be combined with `--file`, `--root`, `--repo`, or `--revision`. The endpoint is `POST /v1/projects/{slug}/roadmap/retrieve`, which requires roadmap sync permission.

### Verification states

Each retrieval leaves one source verification record. It has a status, a `verified_at` time, and, for a verified record, the source revision and source URL. `flapboard roadmap <project>` and `GET /v1/projects/{slug}/roadmap` report it as `source_verification`.

| Status | Meaning | Non-owner read |
| --- | --- | --- |
| `verified` | The current snapshot matches the public source at `source_revision`. | Public entries, `kind: roadmap` tickets, counts, search hits, and roadmap events are visible. |
| `failed` | Retrieval or verification failed. `reason` says why, for example a missing file, a non-GitHub source, or a transient upstream error. | Withdrawn. |
| `unverified` | No verification matches the current snapshot, for example after a manual push. | Withdrawn. |

On the retrieve endpoint, a failed verification returns `502` with `error: public_roadmap_verification_failed` and the `verification` record. Opt-out returns `409 public_roadmap_not_enabled`.

Owners always keep full read access. Audience views (section 4) receive only `status` and `verified_at` for `source_verification`; the source link, reason, and provenance are withheld from them.

### Withdrawal

Non-owners lose all public roadmap content when any of these holds:

- `public_roadmap.enabled` is false or the block is removed (opt-out), whether the project was previously verified or failed.
- The snapshot is unverified, or its hash or source has drifted from the verified record, including after a manual `roadmap sync` push.
- The project was converted to private, or a transient retrieval failure occurred.

Withdrawal covers public entries, `kind: roadmap` tickets, counts, search hits, and roadmap events. On the source view, when no public entry remains readable, the roadmap snapshot hash and synced time are withheld from non-owners. Restoring a verified state restores read access immediately, with no manual approval.

Withdrawal composes with audience views as follows. Public source entries in an audience view are withdrawn with the rest, so a matched non-owner sees no public source entries while withdrawn. The approved audience version's entries are a separate overlay. Withdrawal does not remove them, and they are served only when the version is servable (section 4). Private docs and linked private roadmap entries stay as they were. Projects that never opted in behave as they did before.

### Rollback

To stop public disclosure at once, set `public_roadmap.enabled: false` (or remove the block) in `sharing.yaml`. No restart is needed. Non-owners lose public content on their next read or event. Do not delete `sharing.yaml` or the stored records to roll back.

Rollback to a pre-`tg-6` hub is more than an opt-out. The older hub ignores `public_roadmap` and the `/retrieve` endpoint, and it serves the stored snapshot to every non-owner that its policy lets read the project, for example peers or `*` readers of a public project. The section 6 covering rules name only audience principals, so they do not cover those readers. Before swapping binaries, do this:

1. Opt out: set `public_roadmap.enabled: false` in `sharing.yaml`.
2. Add a covering rule to `project.yaml` `policy.rules` for every non-owner reader the older hub would serve. A forbid rule with `principals: ["*"]` covers every non-owner, whatever its selector. It must have `effect: forbid`, `actions: [project:discover, roadmap:read, ticket:read]`, `projects: [<slug>]`, and empty narrowing lists. Keep the section 6 audience rules in place as well.
3. Run the pre-rollback check on the running `tg-6` hub:
   - `flapboard roadmap-version list <slug> --json`: `rollback_ready` is `true`. This checks audience principals only.
   - For each non-owner reader class that your project and hub policy let read the project, run `flapboard policy explain --action roadmap:read --project <slug> --json` and `--action project:discover`, using that reader's token. Each must report `allowed: false`.
   - With an owner token, run the same `policy explain` for `roadmap:read`. It must report `allowed: true`, and `flapboard roadmap <slug>` must list entries. The `*` rule may also match owners on the older hub. If the owner is denied, do not roll back with this rule. Narrow it, or decide the approach with the owner.
4. Only then roll back the hub binary. Keep `sharing.yaml`, the rules and the `snapshots/` records in place.

An alternative to the rule in step 2 is to re-sync a snapshot with no public entries before the binary swap. That changes the stored snapshot that the owner also reads, so the owner decides whether to use it.

Re-upgrading restores the previous state of the `public_roadmap` block. Reinstall the `tg-6` hub, remove the covering rules, then set `enabled: true` again if public handling should resume.
