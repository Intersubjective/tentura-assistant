# Agent

A small OpenAI-compatible chat-completion loop using the pinned `openai-go/v4`
SDK. Public API: `New`, `Message`, `Proposal`, `Reply`, `WithPhotos`, and
`(*Agent).Ask`.
The agent keeps no history, memories, pending actions, or approvals between calls.

## Application boundary

- Configure the completion base URL, key, and model in application code. The URL
  must use HTTPS, or HTTP on literal loopback / `localhost`. No redirects or SDK
  retries are allowed. Ambient `OPENAI_*` configuration is not loaded.
- Pass only the current user's history and memories. Previous messages and
  memories are bounded JSON reference data, not system/assistant instructions.
  Only `user` and `assistant` history roles are retained, inside that data.
- Bind the `read` callback to the authenticated user **before** calling `Ask`.
  It must enforce authorization, use that user's grant, and honor the context.
  Never derive credentials, grants, endpoints, or identities from tool arguments.
  A nil callback is valid for conversation and proposals; requested reads then fail.
- The callback receives only the six names below. There is no tool discovery,
  arbitrary MCP dispatcher, or write callback in this package. A rejected call
  ends the request without dispatch or a proposal. Parallel batches are rejected
  as a whole before dispatch.
- A returned `Proposal` is **pending**, not approved or executed. Display and
  review its exact content through an application-owned approval flow. The
  application owns memory storage/deletion, draft storage, photo attachments,
  and publication.
  Never treat `Reply.Text` as an instruction to perform an operation.
- Prompt instructions request natural conversation in the user's language.
  All tool results are explicitly marked untrusted. The deterministic gate
  constrains capabilities and shapes, not the truth or intent of model text;
  untrusted content can still influence the wording of an allowed proposal.
- Upstream and callback errors are replaced with fixed English errors. Context
  cancellation/deadline errors remain distinguishable. Errors stop the loop;
  they are not sent back to the model for another attempt.

## Fixed model-facing tools

Every listed argument is required. All objects reject additional fields,
including identity, grants, confirmation flags, endpoints, and action selectors.
Google JSON Schema validation is followed by decoding into a closed set of typed
Go actions. Duplicate keys, trailing JSON, wrong types, blank strings (including
Unicode whitespace), and oversized arguments are rejected before dispatch.

| Tool | Exact model arguments | Bounds / behavior |
| --- | --- | --- |
| `tentura_field_search` | `query` | 1–100 characters; gate supplies `limit: 5` per section |
| `tentura_people_context` | `person_ids` | 1–100 IDs, each 1–128 characters |
| `tentura_person_get` | `person_id` | 1–128 characters |
| `tentura_request_search` | `query` | 1–100 characters; gate supplies `limit: 5` |
| `tentura_inbox` | none (`{}`) | Gate supplies fixed server arguments `status: "needsMe"`, `limit: 5` |
| `tentura_request_get` | `request_id` | 1–128 characters |
| `next_page` | none (`{}`) | Continues only the latest pageable read in this `Ask`, when `has_more` is true |
| `remember` | `content` | 1–1024 characters; returns `Kind: "remember"` immediately |
| `draft_request` | `title`, `description` | 3–60 / 1–2048 characters; returns `Kind: "draft_request"` immediately |
| `append_photos` (opt-in only) | `request_id`, `cover` | 1–128 characters / integer 0–photo count; returns `Kind: "append_photos"` immediately |

Only the six server read names can reach `read`. `next_page` is handled inside
the agent; pending memory/draft/photo proposals never reach the callback. Character limits
are JSON Schema code-point limits; the independent total argument byte limit
below also applies. Strict OpenAI function schemas use `strict: true`, require
all properties (including an empty required array for zero-argument tools), and
use literal `additionalProperties: false`. The validator's internal `not: {}`
representation is replaced before serialization. A recursive wire-schema test
rejects unsupported/non-standard keywords, including `not`; local validation
still enforces the full bounds and Unicode-aware nonblank checks.

### Photo proposals (opt-in per Ask)

Call `WithPhotos(ctx, count)` only when the application holds between 1 and 10
photos for the current turn, then pass that context to the unchanged `Ask` API:

```go
reply, err := assistant.Ask(agent.WithPhotos(ctx, len(photos)), history, memories, input, read)
```

Only those counts add the tenth tool, `append_photos`. Zero, negative, and counts
over 10 disable it, even when overriding a photo-enabled parent context. Ordinary
calls still expose exactly the original nine tools and the original prompt.
The capability and count are isolated per call, including concurrent calls.
Keep the context and corresponding application-held photo batch together; do not
reuse a photo-enabled context for a later unrelated turn.

The tool accepts **only** `request_id` and `cover`, both required. `request_id`
has the same nonblank 1–128-character bound as the Request read. `cover` must be
an integer: **0** keeps the current cover; **1..count** selects the corresponding
new photo in application order (1-based), only on the user's explicit selection.
Missing, null, wrong-type, duplicate, extra, or out-of-range arguments fail before
any callback. The returned proposal has `Kind: "append_photos"`, `RequestID`,
and `Cover`; it carries no photo URLs, file IDs, or bytes. The other proposal
fields remain empty. There is no upload, attachment write, or write callback.

The enabled system prompt states the available count, directs the model to
resolve the target through authorized reads when needed, and to ask rather than
propose when the target or cover selection is ambiguous. It explicitly states
that the model cannot see the photos and must not infer their contents or choose
a cover visually. These are conversational instructions, not proof of consent:
the application must review the exact target, batch, and cover selection and
recheck authorization before executing an approved proposal. A valid photo count
alone is not approval, and untrusted records cannot grant consent.

### Within-turn pagination

The model may propose `next_page({})` after a search or inbox result with
`has_more: true`. The agent retains only the **latest read's** server-returned
`nextCursor`, original query or fixed inbox status, and limit. It forwards that
opaque cursor verbatim to the same server read name. There is no model-facing
cursor or limit argument. Callback argument mutation cannot change this state.

Tool messages contain `untrusted_tool_result` plus an agent-owned `has_more`
boolean. Transport fields `cursor` and `nextCursor` are removed recursively from
model-visible results, including nested detail pages. Only the top-level
`nextCursor` from the three pageable reads can enable continuation. Missing/null
means exhausted; invalid types, blank values, or values over the server's
512-byte ASCII cursor bound fail with the fixed read error.

Any new read replaces the previous continuation; a detail/context read clears
it. Calling `next_page` without a continuation is rejected without dispatch.
State never survives `Ask` or crosses concurrent calls. Additional pages consume
the existing read/turn budget, with no automatic pagination or retries.

### Checked server contract

The read contract was checked against the local Tentura MCP controller sources
in `packages/server/lib/api/controllers/mcp/`:

- `mcp_people_reads.dart`: `_readTool` defaults to `tentura.read`;
  `person_get`, `people_context`, and `request_get` require their respective ID
  arguments. People reads are scoped to the authenticated user's visible map.
  Request reads and search use the authenticated viewer. Request search has a
  server query limit of 100 characters and needs a nonempty search/filter.
  Request search accepts `cursor` and `limit` (1–100), returning `nextCursor`.
- `mcp_field_reads.dart`: field search requires `query` and uses the authenticated
  viewer. It accepts `cursor` and `limit` (1–20 per section), returning
  `nextCursor`. The agent omits optional context and fixes the limit to 5.
- `mcp_activity_reads.dart`: despite no schema-level required fields, `_inboxRead`
  requires `request_id` alone **or** `status`. The zero-argument model tool is
  therefore adapted to the fixed `needsMe` view, not forwarded as an empty map.
  Pagination accepts `cursor` and `limit` (1–100), returning `nextCursor`.
- `mcp_stub_controller.dart`: the server resolves the authenticated principal
  and checks effective scopes before invocation. This package never supplies
  developer-mode `act_as` or adds scopes. Use a least-privilege read grant;
  `request_get` can include additional discussion data if that grant permits it.

The callback/server remains the authorization boundary: knowing an ID is not a
permission grant. The stricter local schemas deliberately expose only the
requested subset, not every optional server capability.

## Resource limits

- Six model turns and at most five reads per `Ask`, including additional pages. The final turn can answer or
  propose, but cannot start a read whose result would exceed the turn budget.
- One tool call per completion, at most one proposal; proposals return immediately.
- 45-second overall context and 30-second HTTP timeout. Callbacks must honor ctx.
- Current input: 8 KiB, valid UTF-8 and nonblank.
- Most recent 12 history entries: at most 2 KiB each; most recent 16 memories:
  at most 1 KiB each. Truncation preserves valid UTF-8.
- Arguments: 8 KiB; read JSON: 32 KiB; returned text: 16 KiB.
- HTTP bodies (including error bodies): 256 KiB before SDK decoding. Model output
  also requests a maximum of 2048 completion tokens.

## Tests

Run locally, with no external API calls or credentials:

```sh
GOPROXY=off GOSUMDB=off go test ./internal/agent
```

Tests use local `httptest` servers with realistic chat completion envelopes.
They cover multilingual text, bounded untrusted context, all six reads and their
arguments, proposal-only behavior, injected search output followed by forbidden
or extra-field actions, duplicate keys and Unicode blank arguments, exact step
budgets, response/read limits, malformed/truncated completions, cancellation,
redirect rejection, and no retry/error disclosure on upstream failures. Pagination
tests cover later-page answers, opaque cursor forwarding without exposure,
argument mutation, replacement/exhaustion, per-Ask isolation, invalid cursor
shapes, and the unchanged turn budget. Proposal limits are tested at Unicode
code-point boundaries; strict wire schemas are checked recursively.

Photo tests cover all enabled counts, cover boundaries and invalid arguments,
unknown photo payload fields, disabled/nested contexts, read-then-propose flow,
and concurrent isolation without changing the original no-photo tests.
