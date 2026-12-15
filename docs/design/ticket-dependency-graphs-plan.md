---
title: Policy enforcement and ticket dependency graphs
status: accepted
stage: DECIDED
planning-actions: none
next: Land policy and sharing checks before graph exposure.
depends-on: ticket-dependency-graphs.md
---

# Policy enforcement and ticket dependency graphs

**Status:** 2026-12-14. Implementation authorized. Use the [graph design](ticket-dependency-graphs.md), [action defaults](policy-and-external-lifecycle.md#authorize-actions-not-awareness) and [sharing rules](scoped-docs-and-roadmaps.md#public-sources-and-approved-private-versions).

**Needs your ruling:** None.

## Build boundaries

Use synthetic fixtures, not live services. Do not publish, migrate live data or alter host configuration. Keep older clients, routes and YAML working. Preserve canonical Markdown before derived SQLite and event updates. Every task starts with failing behavioral tests and ends with targeted tests and the repository gate. Keep shared Go cache settings. Read the linked design before coding. Recheck current symbols rather than relying on line numbers.

Fences list exact repository-relative files, including planned new files, not directories or globs. Delivery classification must inspect the task and current tree rather than copy the fence. If additional files are necessary, stop and report the required fence correction before writing them.

## Tasks

### Task tg-1: Apply read and discovery decisions to existing surfaces

- **After:** none
- **Seat:** build
- **Change:** Connect the existing compartment evaluator to HTTP and web reads. Cover collection, item, alias, search, counts, sidebar, attention, related tickets, exports and live and replayed events. Filter before aggregation and pagination. Preserve explicit token narrowing, normal authorized local use and human-only gates. Coordinate with the later roadmap API work; do not implement new roadmap routes here.
- **Tests first:** Exercise allowed and denied callers against identical synthetic fixtures, including links crossing compartments and revocation during a stream.
- **Fences:** `internal/server/server.go`, `internal/server/server_test.go`, `internal/server/policy_api.go`, `internal/server/policy_api_test.go`, `internal/hub/hub.go`, `internal/hub/hub_test.go`, `internal/index/index.go`, `internal/index/index_test.go`, `internal/web/embed.go`, `internal/web/embed_test.go`, `internal/web/sse_test.go`, `internal/policy/policy.go`, `internal/policy/policy_test.go`.
- **Criteria:**
  - **c1:** Read and discovery decisions agree across all existing surfaces; hidden identifiers, links, counts and events cannot reveal restricted work.
  - **c2:** Authorized users retain access and existing narrower scopes cannot expand. Prove with HTTP, event and web tests.

### Task tg-2: Preserve independently approved project and role pairs

- **After:** tg-1
- **Seat:** build
- **Change:** Extend config resolution and policy principals with additive approved bindings. Evaluate each pair independently, combine grants, then enforce explicit prohibitions, human requirements and disclosure policy. Preserve legacy tokens. No new launcher wire contract or permissions inferred from Git. Document policy configuration and explain results.
- **Tests first:** Reverse binding order, remove one pair, mix reporter and maintainer, verify denial versus missing grant and human-only actions.
- **Fences:** `internal/config/config.go`, `internal/config/config_test.go`, `internal/policy/policy.go`, `internal/policy/policy_test.go`, `internal/server/server.go`, `internal/server/server_test.go`, `internal/cli/policy.go`, `internal/cli/policy_test.go`, `internal/model/model.go`, `internal/model/model_test.go`, `docs/reference/policy-bindings.md`.
- **Criteria:**
  - **c1:** Authorization is independent of ordering and never combines one project's role with another project. Explicit restrictions and legacy scopes remain effective.
  - **c2:** Audit and explanation identify the participant and relevant binding, not the first project or an actor assertion.

### Task tg-3: Apply configurable action defaults to external contributions

- **After:** tg-2
- **Seat:** build
- **Change:** Implement the revised action defaults in the policy design. Align evaluation, explain, external intake, attention and decision requests. Keep existing explicit quarantine overrides, author rules and human-only routes. Update the lifecycle specification and regenerate if transitions change. Do not execute repository work. Document configuration and migration.
- **Tests first:** Compare a bug label alone, an independently verified regression, ambiguous behavior, feature assessment, proposed design, roadmap edit, publication and project overrides against identical untrusted input.
- **Fences:** `internal/policy/policy.go`, `internal/policy/policy_test.go`, `internal/config/config.go`, `internal/config/config_test.go`, `internal/hub/external.go`, `internal/hub/external_test.go`, `internal/hub/outbox_gates.go`, `internal/server/policy_api.go`, `internal/server/policy_api_test.go`, `internal/server/outbox_gates.go`, `internal/server/outbox_gates_test.go`, `internal/cli/policy.go`, `internal/cli/policy_test.go`, `internal/lifecycle/lifecycle.go`, `docs/design/external-lifecycle.sm`, `docs/reference/policy-action-defaults.md`.
- **Criteria:**
  - **c1:** Consideration is allowed without routine admission; only verified defects default to scoped repair and tests. Features require human judgment before design or writes. Each publication action remains independent.
  - **c2:** Hub and project overrides can change defaults without code changes. Explain and actual outcomes agree. Legacy holds and existing human-only safeguards work.

### Task tg-4: Record attributable ticket and comment trust changes

- **After:** tg-3
- **Seat:** build
- **Change:** Add durable per-item trust history and policy-checked changes for authorized users, agents and named rules. Keep provenance independent. Emit filtered events and expose history through existing ticket surfaces. Preserve old writers or explicitly gate new metadata until compatible.
- **Tests first:** Cover a bot rule, unrelated commenter, concurrent edits, replay, reindex and unauthorized changes.
- **Fences:** `internal/model/model.go`, `internal/model/model_test.go`, `internal/store/store.go`, `internal/store/store_test.go`, `internal/hub/hub.go`, `internal/hub/hub_test.go`, `internal/index/index.go`, `internal/index/index_test.go`, `internal/server/server.go`, `internal/server/server_test.go`, `internal/cli/cli.go`, `internal/cli/cli_test.go`, `internal/web/embed.go`, `internal/web/embed_test.go`, `internal/web/templates/ticket.html`, `docs/reference/ticket-trust.md`.
- **Criteria:**
  - **c1:** Prior and new trust, authenticated actor or rule, reason, time and source survive reindex. A reply, admission or fix never silently promotes trust.
  - **c2:** Changes notify only eligible subscribers and do not transfer authority to other contributions.

### Task tg-5: Serve independent charters and approved roadmap versions

- **After:** tg-4, item-scoped-docs-and-roadmaps-dr-4
- **Seat:** build
- **Change:** Extend project metadata and snapshot storage for a separately shareable charter, related repositories, one roadmap source and approved audience versions independent of Git. Select views before search, counts, notifications and links. Record publication, approval, revision and verification separately. Include documented CLI and API workflows.
- **Tests first:** Exercise opposing directions, disallowed fallback, changed disclosure and unlisted projects, and reindex.
- **Fences:** `internal/model/model.go`, `internal/model/model_test.go`, `internal/config/config.go`, `internal/config/config_test.go`, `internal/store/snapshots.go`, `internal/store/snapshots_test.go`, `internal/hub/roadmap.go`, `internal/hub/roadmap_test.go`, `internal/index/index.go`, `internal/index/index_test.go`, `internal/server/server.go`, `internal/server/roadmap_api_test.go`, `internal/cli/cli.go`, `internal/cli/cli_test.go`, `internal/web/embed.go`, `internal/web/embed_test.go`, `docs/reference/roadmap-sharing.md`.
- **Criteria:**
  - **c1:** A charter can be shared without roadmap access. Approved private views never reveal a more detailed version, even indirectly.
  - **c2:** Existing single-repo projects remain compatible and verification does not rewrite publication history.

### Task tg-6: Retrieve opted-in public roadmaps without a checkout

- **After:** tg-5
- **Seat:** build
- **Change:** Connect public-only retrieval of the selected source to normal sync, without independent probing, private credentials, local checkout or new scheduler. Coalesce refresh requests. Keep overlays and linked private files separate. Document enablement and verification failures.
- **Tests first:** Use synthetic upstreams for opt-out, unchanged revision, private conversion, transient failure and restored access.
- **Fences:** `internal/hub/roadmap.go`, `internal/hub/roadmap_test.go`, `internal/config/config.go`, `internal/config/config_test.go`, `internal/cli/cli.go`, `internal/cli/cli_test.go`, `docs/reference/roadmap-sharing.md`.
- **Criteria:**
  - **c1:** Public content is transparent across participants only while public handling is enabled and the source remains verifiably public. No private fallback or duplicate polling.
  - **c2:** Verification timestamps, source links and failure state are honest; quiet time alone does not trigger regeneration.

### Task tg-7: Preserve an acyclic graph of attributable ticket dependencies

- **After:** tg-6
- **Seat:** build
- **Change:** Extend existing depends_on writes in hub and store. Serialize final-set validation with canonical writes. Preserve aliases, declaration attribution, removal independence, shared prerequisites and old records. Reject cycles without leaking hidden paths. Do not block lifecycle changes.
- **Tests first:** Concurrent opposing links, batch replacement, duplicate paths, moved tickets, legacy loops and missing targets.
- **Fences:** `internal/model/model.go`, `internal/model/model_test.go`, `internal/store/store.go`, `internal/store/store_test.go`, `internal/hub/hub.go`, `internal/hub/hub_test.go`, `internal/index/index.go`, `internal/index/index_test.go`, `docs/reference/ticket-dependencies.md`.
- **Criteria:**
  - **c1:** No successful combination of edits creates a cycle. Existing damaged data remains inspectable and repairable after reindex.
  - **c2:** Ownership and declaration are distinct, stable through moves; no schedule or execution behavior is introduced.

### Task tg-8: Expose graph facts and lifecycle subscriptions to agents

- **After:** tg-7
- **Seat:** build
- **Change:** Replace terminal-equals-fulfilled assumptions in downstream events and attention. Add policy-filtered graph reads, pagination, lifecycle subscriptions, CLI and API documentation. Keep existing event names for valid cases. Use the design's fulfillment table and stop propagation at fulfilled boundaries.
- **Tests first:** Decline, reopen, independent completion, event gaps, hidden intermediate, pagination, diamond graph and partial reads.
- **Fences:** `internal/model/model.go`, `internal/model/model_test.go`, `internal/hub/hub.go`, `internal/hub/hub_test.go`, `internal/index/index.go`, `internal/index/index_test.go`, `internal/server/server.go`, `internal/server/server_test.go`, `internal/cli/cli.go`, `internal/cli/cli_test.go`, `docs/reference/ticket-dependencies.md`.
- **Criteria:**
  - **c1:** No rejection announces success, changes downstream status or prevents work. Eligible subscribers can request each lifecycle transition without adding a dependency.
  - **c2:** Graph output is bounded, deduplicated and honest about incompleteness, with no hidden nodes or inferred links disclosed.

### Task tg-9: Support human requests as ordinary tickets

- **After:** tg-8
- **Seat:** build
- **Change:** Support recording human decisions through a requesting agent or another authorized participant on normal tickets in an adopted personal project. Preserve distinct requester, respondent and recorder identities. Reuse ticket threads, permission checks and project lists. No separate dashboard or new browser approval controls.
- **Tests first:** Demonstrate multiple gates, failed QA with added repairs, refusal vs completed decision and attempts to substitute an agent record for human authorization.
- **Fences:** `internal/model/model.go`, `internal/model/model_test.go`, `internal/hub/hub.go`, `internal/hub/hub_test.go`, `internal/policy/policy.go`, `internal/policy/policy_test.go`, `internal/server/server.go`, `internal/server/server_test.go`, `internal/cli/cli.go`, `internal/cli/cli_test.go`, `docs/reference/human-requests.md`.
- **Criteria:**
  - **c1:** Human requests are ordinary graph nodes, appear in the person's queue and can be managed only within the authorized request scope.
  - **c2:** Recording a conversation does not grant permission to publish or perform human-only actions.

### Task tg-10: Display an interactive dependency diagram on tickets

- **After:** tg-9
- **Seat:** build
- **Change:** Extend the embedded ticket view using the same scoped graph data as the CLI. Group by project, expand and collapse contributions, navigate dependencies and dependents, show link attribution, highlight active work and declined paths. Retain a keyboard-accessible linked list and disk/embedded parity.
- **Tests first:** Render the export example, isolated ticket, shared prerequisite, inaccessible nodes, long graph and partial read failure. Verify browser behavior at narrow and wide widths.
- **Fences:** `internal/web/embed.go`, `internal/web/embed_test.go`, `internal/web/templates/ticket.html`, `internal/web/static/style.css`, `internal/server/server.go`, `internal/server/server_test.go`, `docs/reference/ticket-dependencies.md`.
- **Criteria:**
  - **c1:** An interactive diagram rooted at any ticket exposes actual statuses and ownership without invented phases, scheduling or percentages.
  - **c2:** Accessible list and diagram agree with the agent view and remain usable with hidden, partial and stale results.
