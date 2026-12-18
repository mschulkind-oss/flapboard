# Human requests

A human request is an ordinary ticket that asks a person to decide or approve something. It sits in the
person's project queue, marked with its type. The answer is an ordinary comment with a response record.
The design rationale is in [Recording requests and responses](../design/ticket-dependency-graphs.md#recording-requests-and-responses);
this page covers the flow and the operator-facing details.

## Flow

1. File the request in a managed project (not `inbox`):

   ```sh
   flapboard file --project tillr --kind task --title "Approve v2 cutover" \
     --request approval --body-file cutover.md
   ```

   `--request decision` or `--request approval` calls `POST /v1/requests`. It is refused with
   `--siding`/`--external`, and it skips the pre-file duplicate check.

2. The request shows in `flapboard list --project tillr` and `flapboard show <id>` with its type and
   latest outcome, e.g. `[request: approval, no response yet]`.

3. Record the answer:

   ```sh
   flapboard comment TILLR-42 --response granted --respondent matt --body "Approved after review."
   ```

   `--response` calls `POST /v1/tickets/{id}/responses`. `--respondent` is required with `--response`
   and is refused without it before any request is sent. `--edit`, `--public` and `--close-issue` cannot be
   combined with `--response`.

   Outcomes by type:

   | Request type | Outcomes |
   | :--- | :--- |
   | `decision` | `answered` |
   | `approval` | `granted`, `refused`, `changes_requested` |

4. Resolve the request. `flapboard update <id> --status resolved` succeeds only once `latest_outcome` fulfils
   the request (`answered` for a decision, `granted` for an approval). Otherwise the hub returns
   `409 request_unfulfilled`, and the CLI prints that message as returned. Recording a response never
   changes status.

## Routes

| Route | Purpose | Ordinary-route body keys |
| :--- | :--- | :--- |
| `POST /v1/requests` | File a request: the ticket-create body plus `type`. | Ordinary create routes reject `request`, `response`, `requester` and `recorder` with `400`, naming this route. |
| `POST /v1/tickets/{id}/responses` | Record an answer: the comment body plus `outcome` and `respondent`. | Ordinary comment routes reject the same keys. |

The hub sets `requester` and `recorder` from the authenticated principal. A caller-supplied value is
refused. Responses are always internal visibility; `public` is refused.

## Record files

Under each ticket directory:

- `request.yaml`: `type`, `requester`, `filed_at`. Written once, on filing.
- `responses/<comment ULID>.yaml`: `outcome`, `respondent`, `recorder`. Written once, keyed by the ULID in
  the comment's file name.

Records are written before the `ticket.md` or comment file they belong to. An orphan record (with no
ticket or comment) is ignored. `latest_outcome` is derived on every read from the response on the
highest comment sequence number; it is never stored. In JSON, the blocks appear as `request` on tickets
and `response` on comments. `flapboard show --json` and `flapboard list --json` pass them through unchanged.

## Scope and redaction

- Filing evaluates `ticket:file`; recording a response evaluates `ticket:comment`.
- `requester` and `recorder` are blanked for viewers who may not read them as actors. `respondent` is free text.
- Requests do not change policy: a response never satisfies `require_human`, approves outbox or policy
  items, or feeds a policy decision.

## Version skew and rollback

- An older daemon has neither route. Its plain `404` is reported by the CLI as client/server version skew
  with an upgrade hint, e.g. `POST /v1/requests returned 404 (client/server version skew): upgrade the flapboard hub server ...`.
  The CLI never falls back to the ordinary create or comment routes, so nothing is written.
- An older daemon reads only `ticket.md` and comment files and ignores the record files. It never rewrites
  them. It does not run the fulfillment guard, so a request it resolves is shown with its real
  `latest_outcome` (possibly empty), never as granted.
- Rolling back and forward loses no request data. `flapboard reindex` on a current daemon rebuilds the
  records from the files.
