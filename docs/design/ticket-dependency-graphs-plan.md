---
title: Policy enforcement and ticket dependency graphs
status: accepted
stage: DECIDED
planning-actions: none
next: Land policy and sharing checks before graph exposure.
depends-on: ticket-dependency-graphs.md
---

# Policy enforcement and ticket dependency graphs

**Status:** 2026-12-15. Implementation authorized. Planned against `43d10d6`. Clarified the inputs to existing read and discovery checks. Use the [graph design](ticket-dependency-graphs.md), [action defaults](policy-and-external-lifecycle.md#authorize-actions-not-awareness) and [sharing rules](scoped-docs-and-roadmaps.md#public-sources-and-approved-private-versions).

**Needs your ruling:** None.

## Build boundaries

Use synthetic fixtures, not live services. Do not publish, migrate live data or alter host configuration. Keep older clients, routes and YAML working. Preserve canonical Markdown before derived SQLite and event updates. Every task starts with failing behavioral tests and ends with targeted tests and the repository gate. Keep shared Go cache settings. Read the linked design before coding. Recheck current symbols rather than relying on line numbers.

Fences list exact repository-relative files, including planned new files, not directories or globs. Delivery classification must inspect the task and current tree rather than copy the fence. If additional files are necessary, stop and report the required fence correction before writing them.

The linked designs win on behavior; the tree wins on code facts. Stop and report a non-cosmetic conflict instead of changing the contract or widening a fence.

## Test contracts and reuse

The test names below are required additions, not claims that the graph is implemented. Put each named test in the task's fenced test file in every listed package, with subtests for the assigned cases. Task tg-5's `internal/server/roadmap_api_test.go` is a planned new file; the other fenced test files already exist. Each Verify command first requires an exact test inventory match in every package, then runs those tests uncached with the race detector. Missing tests must fail rather than produce a green `no tests to run`. Tests must assert behavior through consumer interfaces; empty tests, skipped required cases and source-string checks alone are not proof. Record the failing behavioral run before implementation and the passing run after it. Run `just check-ci` as well before delivery; the repository gate alone does not satisfy Verify.

- Reuse `newTestServer` and `doReq` in `internal/server/server_test.go` for isolated HTTP stores and authenticated requests; exercise live and replayed event delivery there, not just rendered SSE script strings in `internal/web/sse_test.go`.
- Follow `TestCLIPolicyExplainAndRules` in `internal/cli/policy_test.go` for CLI-to-server policy proof, and `TestCompartmentReadAndDiscoverPolicy` in `internal/policy/policy_test.go` for evaluator fixtures.
- Follow `TestSyncRoadmapAndDocsPersistence` in `internal/hub/roadmap_test.go` for adopted synthetic projects and snapshot persistence. Retrieval tests must serve upstreams on loopback with `httptest`, record requested URLs and reject any non-fixture request. Never call GitHub or live sources.
- Follow `TestIndexFTS5AndRebuild` in `internal/index/index_test.go` for rebuild proof. Compare canonical files as well as index results after injected failures.
- Reuse `NewRenderer` and the embedded/disk rendering patterns in `internal/web/embed_test.go`. There is no browser interaction harness in this tree. Task tg-10 must add its browser test within `internal/server/server_test.go`, using installed local browser tooling without adding dependencies or files outside its fence. If that cannot run within the fence, stop and report the missing prerequisite. Missing browser tooling must fail the browser test, never skip it; rendering assertions alone do not prove interaction.

## Tasks

### Task tg-1: Apply read and discovery decisions to existing surfaces

- **After:** none
- **Seat:** build
- **Change:** Connect the existing compartment evaluator to HTTP and web reads. Cover collection, item, alias, search, counts, sidebar, attention, related tickets and both live and replayed events. Filter before aggregation and pagination. Preserve explicit token narrowing, normal authorized local use and human-only gates. Coordinate with the later roadmap API work; do not implement new roadmap routes here.
- **Read inputs (designer decision, owner may overturn):** Apply [OQ-DR1](scoped-docs-and-roadmaps.md#OQ-DR1) without adding a sharing format. For `project:discover` use the candidate project's slug and effective boundary. For `ticket:read` resolve aliases first and use the ticket's current owning project and its effective boundary, including on event delivery and replay. Both resources lack disclosure declarations: pass `private` and no audience tags. Neither doc sidecars, ticket labels, comment visibility nor compartment grants supply those declarations. The evaluator's owning-project and hub-level defaults still apply, subject to explicit restrictions. A non-owner project cannot see either resource even with a compartment grant.
- **Disclosure:** Require discovery to expose a project and both discovery and ticket read to expose a ticket identifying it. Check each linked endpoint independently. Omit unresolved or denied targets; return `404` for direct lookups of hidden resources.
- **Read principals (designer decision, owner may overturn):** Keep each route's existing authentication requirements. On routes accepting web sessions, use the first applicable source below for reads only. Never derive authority from `X-Actor`, combine credentials or retry a denied decision with a broader identity.
  1. An explicit `Authorization` header requires a valid bearer; reject an invalid header. With no header, use a valid web token cookie. For either token use `MatchTokenScope` and `PrincipalFromToken`, enforcing the same project bounds and trusted scope checks before evaluation, even alongside a human session.
  2. An absent or unmatched web token cookie supplies no identity or scope. Continue to the existing session checks: a verified human session still yields `HumanPrincipal()` even with a stale cookie.
  3. A Tailscale login accepted by the existing trust and allowlist checks maps to non-human `PrincipalHub` with ID `hub:web-tailscale`. Where web authentication is disabled, otherwise credential-free web reads use non-human `PrincipalHub` with ID `hub:web-local`. Neither opens bearer-only routes nor grants writes or human approval. Without an accepted source, deny.
- **Scope:** Intersect every source with trusted `X-Scope-Project` when present. Reject a conflict with token bounds rather than dropping the scope. Keep these web mappings out of write and human-only authorization.
- **Tests first:** Exercise allowed and denied callers against identical synthetic fixtures, including links crossing compartments and revocation during a stream. Cover private resources under a compartment grant, independent discovery and read denials, bearer/cookie scope parity, a verified human session with a stale cookie (retain access) and with a valid scoped cookie (retain scope), trusted and rejected Tailscale logins, and auth-disabled web reads without human privileges.
- **Build order (designer guidance, owner may overturn):** Work through these checkpoints as one change. Add one `TestTG1ReadDiscovery` per package first, grouping the server cases under one entry point. Use a visible ticket, a higher-ranked hidden match, a hidden project and a moved target. Record a failing behavior, not just a missing test name. Run each package's cases as its checkpoint is built; only the complete five-package Verify run proves coverage. Do not land the detail handler alone.
  1. **Policy and server identity.** In `policy`, tabulate discovery and read outcomes separately, including an explicit prohibition on each action. In `server`, test the credential and scope combinations above. Resolve one bounded reader per request and reuse its project and current-ticket checks for API and web detail. Compare canonical and alias lookups with a missing ticket.
  2. **Index selection.** Pass a request-specific visibility predicate down through the hub without putting authentication in SQLite. When filtering in Go, bypass early SQL limits in list and ranked search. Apply the predicate before a row consumes a result slot, including each status before merging. In `index`, request one result with the denied row first in each ordering; expect the next visible row and only its search snippet.
  3. **Hub totals and collections.** In `hub`, derive counts from eligible rows before taking the page, not by dropping projects from unrestricted totals. Test a discoverable project with denied tickets alongside a hidden project. Use the same selection for lists, search, sidebar and attention. In `server`, compare totals and page contents with a fixture containing only the permitted rows. Check the JSON responses from `GET /v1/tickets` and `GET /v1/search` for hidden identifiers and snippets. These responses supply the CLI's structured list and search output; do not add a separate export route or command.
  4. **Secondary references.** Build response copies, not edits to stored tickets. Resolve and check aliases, related tickets and dependency endpoints before serializing or rendering. Give the web renderer only authorized link targets and check automatic links in Markdown and context values too. In `web`, render allowed, denied and missing references together; assert that only the allowed target gets a ticket link. Check the corresponding structured output in `server`.
  5. **Event delivery.** In `server`, apply the same check immediately before each API replay, API live and web live emission. Retain the reader's bounds but recheck current policy, ownership and referenced endpoints, not just the subscription filter or recorded project. Test revocation during a stream and a move before replay. Follow a suppressed event with an allowed one so the test proves filtering rather than a stalled stream.
- **Verify:** `bash -euo pipefail -c 'for p in ./internal/server ./internal/web ./internal/hub ./internal/index ./internal/policy; do go test "$p" -list "^TestTG1ReadDiscovery$" | awk -v name=TestTG1ReadDiscovery "\$0 == name { found = 1 } END { exit !found }"; done; go test -race -count=1 ./internal/server ./internal/web ./internal/hub ./internal/index ./internal/policy -run "^TestTG1ReadDiscovery$"'`
- **Fences:** `internal/server/server.go`, `internal/server/server_test.go`, `internal/server/policy_api.go`, `internal/server/policy_api_test.go`, `internal/hub/hub.go`, `internal/hub/hub_test.go`, `internal/index/index.go`, `internal/index/index_test.go`, `internal/web/embed.go`, `internal/web/embed_test.go`, `internal/web/sse_test.go`, `internal/policy/policy.go`, `internal/policy/policy_test.go`.
- **Criteria:**
  - **c1:** Read and discovery decisions agree across all existing surfaces; hidden identifiers, links, counts and events cannot reveal restricted work.
  - **c2:** Authorized users retain access and existing narrower scopes cannot expand. Prove with HTTP, event and web tests.

### Task tg-2: Preserve independently approved project and role pairs

- **After:** tg-1
- **Seat:** build
- **Change:** Extend config resolution and policy principals with additive approved bindings. Evaluate each pair independently, combine grants, then enforce explicit prohibitions, human requirements and disclosure policy. Preserve legacy tokens. No new launcher wire contract or permissions inferred from Git. Document policy configuration and explain results.
- **Tests first:** Reverse binding order, remove one pair, mix reporter and maintainer, verify denial versus missing grant and human-only actions.
- **Verify:** `bash -euo pipefail -c 'for p in ./internal/config ./internal/policy ./internal/server ./internal/cli ./internal/model; do go test "$p" -list "^TestTG2ApprovedBindings$" | awk -v name=TestTG2ApprovedBindings "\$0 == name { found = 1 } END { exit !found }"; done; go test -race -count=1 ./internal/config ./internal/policy ./internal/server ./internal/cli ./internal/model -run "^TestTG2ApprovedBindings$"'`
- **Fences:** `internal/config/config.go`, `internal/config/config_test.go`, `internal/policy/policy.go`, `internal/policy/policy_test.go`, `internal/server/server.go`, `internal/server/server_test.go`, `internal/cli/policy.go`, `internal/cli/policy_test.go`, `internal/model/model.go`, `internal/model/model_test.go`, `docs/reference/policy-bindings.md`.
- **Criteria:**
  - **c1:** Authorization is independent of ordering and never combines one project's role with another project. Explicit restrictions and legacy scopes remain effective.
  - **c2:** Audit and explanation identify the participant and relevant binding, not the first project or an actor assertion.

### Task tg-3: Apply configurable action defaults to external contributions

- **After:** tg-2
- **Seat:** build
- **Change:** Implement the revised action defaults in the policy design. Align evaluation, explain, external intake, attention and decision requests. Keep existing explicit quarantine overrides, author rules and human-only routes. Update the lifecycle specification and regenerate if transitions change. Do not execute repository work. Document configuration and migration.
- **Tests first:** Compare a bug label alone, an independently verified regression, ambiguous behavior, feature assessment, proposed design, roadmap edit, publication and project overrides against identical untrusted input.
- **Verify:** `bash -euo pipefail -c 'for p in ./internal/policy ./internal/config ./internal/hub ./internal/server ./internal/cli; do go test "$p" -list "^TestTG3ActionDefaults$" | awk -v name=TestTG3ActionDefaults "\$0 == name { found = 1 } END { exit !found }"; done; go test -race -count=1 ./internal/policy ./internal/config ./internal/hub ./internal/server ./internal/cli -run "^TestTG3ActionDefaults$"'`
- **Fences:** `internal/policy/policy.go`, `internal/policy/policy_test.go`, `internal/config/config.go`, `internal/config/config_test.go`, `internal/hub/external.go`, `internal/hub/external_test.go`, `internal/hub/outbox_gates.go`, `internal/server/policy_api.go`, `internal/server/policy_api_test.go`, `internal/server/outbox_gates.go`, `internal/server/outbox_gates_test.go`, `internal/cli/policy.go`, `internal/cli/policy_test.go`, `internal/lifecycle/lifecycle.go`, `docs/design/external-lifecycle.sm`, `docs/reference/policy-action-defaults.md`.
- **Criteria:**
  - **c1:** Consideration is allowed without routine admission; only verified defects default to scoped repair and tests. Features require human judgment before design or writes. Each publication action remains independent.
  - **c2:** Hub and project overrides can change defaults without code changes. Explain and actual outcomes agree. Legacy holds and existing human-only safeguards work.

### Task tg-4: Record attributable ticket and comment trust changes

- **After:** tg-3
- **Seat:** build
- **Change:** Add durable per-item trust history and policy-checked changes for authorized users, agents and named rules. Keep provenance independent. Emit filtered events and expose history through existing ticket surfaces. Preserve old writers or explicitly gate new metadata until compatible.
- **Tests first:** Cover a bot rule, unrelated commenter, concurrent edits, replay, reindex and unauthorized changes.
- **Verify:** `bash -euo pipefail -c 'for p in ./internal/model ./internal/store ./internal/hub ./internal/index ./internal/server ./internal/cli ./internal/web; do go test "$p" -list "^TestTG4TrustHistory$" | awk -v name=TestTG4TrustHistory "\$0 == name { found = 1 } END { exit !found }"; done; go test -race -count=1 ./internal/model ./internal/store ./internal/hub ./internal/index ./internal/server ./internal/cli ./internal/web -run "^TestTG4TrustHistory$"'`
- **Fences:** `internal/model/model.go`, `internal/model/model_test.go`, `internal/store/store.go`, `internal/store/store_test.go`, `internal/hub/hub.go`, `internal/hub/hub_test.go`, `internal/index/index.go`, `internal/index/index_test.go`, `internal/server/server.go`, `internal/server/server_test.go`, `internal/cli/cli.go`, `internal/cli/cli_test.go`, `internal/web/embed.go`, `internal/web/embed_test.go`, `internal/web/templates/ticket.html`, `docs/reference/ticket-trust.md`.
- **Criteria:**
  - **c1:** Prior and new trust, authenticated actor or rule, reason, time and source survive reindex. A reply, admission or fix never silently promotes trust.
  - **c2:** Changes notify only eligible subscribers and do not transfer authority to other contributions.

### Task tg-5: Serve independent charters and approved roadmap versions

- **After:** tg-4, item-scoped-docs-and-roadmaps-dr-4
- **Seat:** build
- **Change:** Extend project metadata and snapshot storage for a separately shareable charter, related repositories, one roadmap source and approved audience versions independent of Git. Select views before search, counts, notifications and links. Record publication, approval, revision and verification separately. Include documented CLI and API workflows.
- **Tests first:** Exercise opposing directions, disallowed fallback, changed disclosure and unlisted projects, and reindex.
- **Verify:** `bash -euo pipefail -c 'for p in ./internal/model ./internal/config ./internal/store ./internal/hub ./internal/index ./internal/server ./internal/cli ./internal/web; do go test "$p" -list "^TestTG5ApprovedViews$" | awk -v name=TestTG5ApprovedViews "\$0 == name { found = 1 } END { exit !found }"; done; go test -race -count=1 ./internal/model ./internal/config ./internal/store ./internal/hub ./internal/index ./internal/server ./internal/cli ./internal/web -run "^TestTG5ApprovedViews$"'`
- **Fences:** `internal/model/model.go`, `internal/model/model_test.go`, `internal/config/config.go`, `internal/config/config_test.go`, `internal/store/snapshots.go`, `internal/store/snapshots_test.go`, `internal/hub/roadmap.go`, `internal/hub/roadmap_test.go`, `internal/index/index.go`, `internal/index/index_test.go`, `internal/server/server.go`, `internal/server/roadmap_api_test.go`, `internal/cli/cli.go`, `internal/cli/cli_test.go`, `internal/web/embed.go`, `internal/web/embed_test.go`, `docs/reference/roadmap-sharing.md`.
- **Criteria:**
  - **c1:** A charter can be shared without roadmap access. Approved private views never reveal a more detailed version, even indirectly.
  - **c2:** Existing single-repo projects remain compatible and verification does not rewrite publication history.

### Task tg-6: Retrieve opted-in public roadmaps without a checkout

- **After:** tg-5
- **Seat:** build
- **Change:** Connect public-only retrieval of the selected source to normal sync, without independent probing, private credentials, local checkout or new scheduler. Coalesce refresh requests. Keep overlays and linked private files separate. Document enablement and verification failures.
- **Tests first:** Use synthetic upstreams for opt-out, unchanged revision, private conversion, transient failure and restored access.
- **Verify:** `bash -euo pipefail -c 'for p in ./internal/hub ./internal/config ./internal/cli; do go test "$p" -list "^TestTG6PublicRetrieval$" | awk -v name=TestTG6PublicRetrieval "\$0 == name { found = 1 } END { exit !found }"; done; go test -race -count=1 ./internal/hub ./internal/config ./internal/cli -run "^TestTG6PublicRetrieval$"'`
- **Fences:** `internal/hub/roadmap.go`, `internal/hub/roadmap_test.go`, `internal/config/config.go`, `internal/config/config_test.go`, `internal/cli/cli.go`, `internal/cli/cli_test.go`, `docs/reference/roadmap-sharing.md`.
- **Criteria:**
  - **c1:** Public content is transparent across participants only while public handling is enabled and the source remains verifiably public. No private fallback or duplicate polling.
  - **c2:** Verification timestamps, source links and failure state are honest; quiet time alone does not trigger regeneration.

### Task tg-7: Preserve an acyclic graph of attributable ticket dependencies

- **After:** tg-6
- **Seat:** build
- **Change:** Extend existing depends_on writes in hub and store. Serialize final-set validation with canonical writes. Preserve aliases, declaration attribution, removal independence, shared prerequisites and old records. Reject cycles without leaking hidden paths. Do not block lifecycle changes.
- **Recovery:** If canonical Markdown succeeds but indexing fails, recover dependency validation from the recorded links before accepting another edit. Under the same serialization, either rebuild the derived graph from canonical data or refuse further edits until recovery succeeds. Never validate against the stale index or roll back a recorded relationship silently.
- **Tests first:** Concurrent opposing links, batch replacement, duplicate paths, moved tickets, legacy loops and missing targets. Inject an index failure after recording A depends on B, then try B depends on A before reindex: reject the cycle, preserve A's recorded link and recover the same graph after reindex. Also prove a valid subsequent edit uses the recorded final set and repeated recovery neither drops links nor duplicates attribution.
- **Verify:** `bash -euo pipefail -c 'for p in ./internal/model ./internal/store ./internal/hub ./internal/index; do go test "$p" -list "^TestTG7DependencyEdits$" | awk -v name=TestTG7DependencyEdits "\$0 == name { found = 1 } END { exit !found }"; done; go test -race -count=1 ./internal/model ./internal/store ./internal/hub ./internal/index -run "^TestTG7DependencyEdits$"'`
- **Fences:** `internal/model/model.go`, `internal/model/model_test.go`, `internal/store/store.go`, `internal/store/store_test.go`, `internal/hub/hub.go`, `internal/hub/hub_test.go`, `internal/index/index.go`, `internal/index/index_test.go`, `docs/reference/ticket-dependencies.md`.
- **Criteria:**
  - **c1:** No successful combination of edits creates a cycle, including after canonical-write/index-failure recovery. Existing damaged data remains inspectable and repairable after reindex.
  - **c2:** Ownership and declaration are distinct, stable through moves; no schedule or execution behavior is introduced.

### Task tg-8: Expose graph facts and lifecycle subscriptions to agents

- **After:** tg-7
- **Seat:** build
- **Change:** Replace terminal-equals-fulfilled assumptions in downstream events and attention. Add policy-filtered graph reads, pagination, lifecycle subscriptions, CLI and API documentation. Keep existing event names for valid cases. Use the design's fulfillment table and stop propagation at fulfilled boundaries.
- **Notifications:** Notify each eligible direct dependent when fulfillment changes (including reopening) or a prerequisite is declined. Emit all-requirements-fulfilled only when the last outstanding requirement becomes fulfilled, never on rejection. Identify each affected relationship, but deduplicate repeated event delivery and multiple paths to the same relationship. Recheck state and access after gaps and reindex; never change downstream lifecycle states.
- **Tests first:** Decline, reopen, independent completion, event gaps, hidden intermediate, pagination, diamond graph and partial reads. Assert recipient sets and notice counts for several direct dependents, the penultimate versus last fulfilled requirement, rejection, duplicate delivery and diamond paths; repeat after catch-up and reindex.
- **Verify:** `bash -euo pipefail -c 'for p in ./internal/model ./internal/hub ./internal/index ./internal/server ./internal/cli; do go test "$p" -list "^TestTG8GraphNotifications$" | awk -v name=TestTG8GraphNotifications "\$0 == name { found = 1 } END { exit !found }"; done; go test -race -count=1 ./internal/model ./internal/hub ./internal/index ./internal/server ./internal/cli -run "^TestTG8GraphNotifications$"'`
- **Fences:** `internal/model/model.go`, `internal/model/model_test.go`, `internal/hub/hub.go`, `internal/hub/hub_test.go`, `internal/index/index.go`, `internal/index/index_test.go`, `internal/server/server.go`, `internal/server/server_test.go`, `internal/cli/cli.go`, `internal/cli/cli_test.go`, `docs/reference/ticket-dependencies.md`.
- **Criteria:**
  - **c1:** Direct-dependent notices cover fulfillment changes and decline exactly once per affected relationship; only satisfaction of the last outstanding requirement announces all fulfilled. No rejection announces success, changes downstream status or prevents work. Eligible subscribers can request each lifecycle transition without adding a dependency.
  - **c2:** Graph output is bounded, deduplicated and honest about incompleteness, with no hidden nodes or inferred links disclosed.

### Task tg-9: Support human requests as ordinary tickets

- **After:** tg-8
- **Seat:** build
- **Change:** Support recording human decisions through a requesting agent or another authorized participant on normal tickets in an adopted personal project. Preserve distinct requester, respondent and recorder identities. Reuse ticket threads, permission checks and project lists. No separate dashboard or new browser approval controls.
- **Tests first:** Demonstrate multiple gates, failed QA with added repairs, refusal vs completed decision and attempts to substitute an agent record for human authorization.
- **Verify:** `bash -euo pipefail -c 'for p in ./internal/model ./internal/hub ./internal/policy ./internal/server ./internal/cli; do go test "$p" -list "^TestTG9HumanRequests$" | awk -v name=TestTG9HumanRequests "\$0 == name { found = 1 } END { exit !found }"; done; go test -race -count=1 ./internal/model ./internal/hub ./internal/policy ./internal/server ./internal/cli -run "^TestTG9HumanRequests$"'`
- **Fences:** `internal/model/model.go`, `internal/model/model_test.go`, `internal/hub/hub.go`, `internal/hub/hub_test.go`, `internal/policy/policy.go`, `internal/policy/policy_test.go`, `internal/server/server.go`, `internal/server/server_test.go`, `internal/cli/cli.go`, `internal/cli/cli_test.go`, `docs/reference/human-requests.md`.
- **Criteria:**
  - **c1:** Human requests are ordinary graph nodes, appear in the person's queue and can be managed only within the authorized request scope.
  - **c2:** Recording a conversation does not grant permission to publish or perform human-only actions.

### Task tg-10: Display an interactive dependency diagram on tickets

- **After:** tg-9
- **Seat:** build
- **Change:** Extend the embedded ticket view using the same scoped graph data as the CLI. Group by project, expand and collapse contributions, navigate dependencies and dependents, show link attribution, highlight active work, outstanding human requests and declined paths. Distinguish each highlight with text, icons or patterns as well as color in the diagram itself. Retain a keyboard-accessible linked list and disk/embedded parity.
- **Tests first:** Add `TestTG10Rendering` in `internal/web/embed_test.go` for embedded/disk parity, isolated ticket, shared prerequisite, inaccessible nodes, long graph and partial read failure. Add `TestTG10BrowserInteraction` in `internal/server/server_test.go`: serve only a local synthetic graph, launch a real browser at 390×844 and 1440×900, expand/collapse groups, follow prerequisites/dependents, inspect attribution and use keyboard navigation. Toggle all three highlights and assert their visible non-color distinctions in the diagram, including outstanding human requests. Assert partial/stale context and refresh behavior; retain screenshots and assertion output as delivery evidence. Browser execution must not use `-short` or skip when unavailable.
- **Browser harness (must):** Within `internal/server/server_test.go`, invoke the provisioned `TG10_PLAYWRIGHT_PYTHON` with an inline Python Playwright script; no repository dependency or extra harness file. Use public PyPI `playwright==1.56.0` and its bundled Chromium 141.0.7390.37 (revision 1194), not a system browser, executable override or browser channel. Assert the package and launched browser versions; missing tooling, libraries or a version mismatch must fail, never fall back or skip. For each viewport/run, launch a new browser with Playwright's temporary profile and a new non-persistent context; close both afterward. Disable background networking and WebRTC non-proxied UDP, block service workers, and install fail-closed context request and WebSocket routing before creating any page: only the exact numeric-loopback fixture origins may connect, including subresources and redirects; abort everything else without DNS resolution. Assert an attempted non-loopback request is intercepted and blocked. No live store, external page, ambient profile or browser connection is permitted.
- **Export scenario:** Add `TestTG10ExportScenario` in `internal/server/server_test.go` using the [complete export example](ticket-dependency-graphs.md#what-a-working-version-must-demonstrate). Exercise the rendered diagram, structured API and CLI graph output, and captured notifications against the same isolated store. The server test can invoke the CLI built from `./cmd/flapboard` without editing CLI files. Show the client starting early, storage adding prerequisites without rewiring the client and the request entering the human queue. Decline a deep prerequisite, fulfill the snapshot by another route, then reopen the snapshot. At each step assert diagram/agent/notice agreement, propagation stopping at fulfilled boundaries and unchanged lifecycle states for every other ticket. Repeat with a shared prerequisite, moved ticket, restricted viewer, concurrent opposite links and reindex. The browser test must exercise this scenario's changing diagram too.
- **Verify:** From the repository root, run the following Bash block on a [Playwright-supported host](https://playwright.dev/python/docs/intro#system-requirements) with `uv`, Go and browser system libraries installed. Provisioning may download public tooling before the test; browser execution must block non-loopback access as above. Missing host prerequisites are a failure to report, not permission to change host configuration or use an ambient browser. The block preserves shared Go caches and clears inherited test flags.

  ```bash
  bash <<'TG10_VERIFY'
  set -euo pipefail
  tools="$(mktemp -d "${TMPDIR:-/tmp}/flapboard-tg10.XXXXXX")"
  trap 'rm -rf "$tools"' EXIT
  uv venv "$tools/venv"
  export TG10_PLAYWRIGHT_PYTHON="$tools/venv/bin/python"
  uv pip install --python "$TG10_PLAYWRIGHT_PYTHON" 'playwright==1.56.0'
  export PLAYWRIGHT_BROWSERS_PATH="$tools/browsers"
  "$TG10_PLAYWRIGHT_PYTHON" -m playwright install chromium
  unset HTTP_PROXY HTTPS_PROXY ALL_PROXY http_proxy https_proxy all_proxy
  export GOFLAGS=
  for spec in ./internal/web:TestTG10Rendering ./internal/server:TestTG10BrowserInteraction ./internal/server:TestTG10ExportScenario; do
    p="${spec%:*}"
    name="${spec#*:}"
    go test "$p" -list "^${name}$" |
      awk -v name="$name" '$0 == name { found = 1 } END { exit !found }'
  done
  go test -race -count=1 ./internal/web ./internal/server \
    -run '^TestTG10(Rendering|BrowserInteraction|ExportScenario)$'
  TG10_VERIFY
  ```
- **Fences:** `internal/web/embed.go`, `internal/web/embed_test.go`, `internal/web/templates/ticket.html`, `internal/web/static/style.css`, `internal/server/server.go`, `internal/server/server_test.go`, `docs/reference/ticket-dependencies.md`.
- **Criteria:**
  - **c1:** An interactive diagram rooted at any ticket exposes actual statuses and ownership without invented phases, scheduling or percentages.
  - **c2:** Accessible list and diagram agree with the agent view and remain usable with hidden, partial and stale results. All three highlights are distinguishable without color in both viewports. The export scenario proves diagram, agent output and notifications agree through decline, alternative delivery and reopening without changing downstream lifecycle states.
