# Flapboard Roadmap

**Reconciled:** 2026-12-12

Prioritize the shared compartment, doc-sync, and PR lifecycle designs ahead of deferred icebox work, keeping the policy engine and `/outbox` gates as the common foundation.

## Next up: Scoped Docs, Roadmaps, and GitHub PR Lifecycle

Settle open design rulings before planning and implementation; both designs share the same `internal/policy` compartments and `/outbox` human gates.

1. [Settle scoped docs, network-synced roadmaps, and compartments](design/scoped-docs-and-roadmaps.md) — defines read/discover boundaries, lazy roadmap materialization, single-admin family access, and bounded instance bridging.
2. [Settle transactional GitHub PR lifecycle](design/github-pr-lifecycle.md) — defines incoming, outgoing, and review-requested PR tracking, PR-attached CI, inline review sync, and SHA-pinned `/outbox` actions.

## Future / Icebox

Deferred work and queued ideas awaiting design after the active designs above are settled.

3. [Read/Discover Boundary Scoping (`FLAPBOARD-17`)](design/scoped-docs-and-roadmaps.md#31-compartments-and-read--discover-policy) — deny-by-default `boundary` (`oss`, `personal`, `family`, `work`) and `read` / `discover` policy actions.
4. [Multi-Human Principals & Scoped External-Peer Onboarding (`FLAPBOARD-18`)](design/scoped-docs-and-roadmaps.md#32-single-admin-family-access-and-bounded-bridging) — named human principals (`human:matt`, `human:hayley`) and scoped peer tokens.
5. **Tiered `inbox` Auto-Router & `ntfy`/Webhook Escalation (`FLAPBOARD-19`)** — opt-in `T0 -> T1 -> T2` `inbox` classifier confined to the sender's permitted target set, plus configurable `ntfy`/webhook escalation timers.
6. **External GitHub Project Event Subscriptions (Releases & Tags)** — opt-in subscriptions for selected events on external GitHub repositories (such as new releases or version tags, e.g., watching upstream `pi` for new release tags so a downstream fork project's `flapboard watch` loop wakes to evaluate or rebase).
