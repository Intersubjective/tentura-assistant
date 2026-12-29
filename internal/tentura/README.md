# Tentura transport client

`tentura` is transport-only: OAuth public-client authorization and authenticated
MCP tool calls. It uses the repository-pinned `mark3labs/mcp-go v1.10.0` streamable
HTTP transport, explicitly pinned to the server's `2025-11-25` handshake. Both
JSON and SSE responses are supported by that SDK.

## Configuration and caller responsibilities

- Pass one HTTPS **origin**, not an MCP URL: `https://tentura.example`.
  The resource and MCP endpoint are always `<origin>/mcp`. OAuth endpoints are
  fixed to `/oauth/authorize`, `/oauth/token`, and `/oauth/revoke`. No endpoint
  discovery, dynamic registration, or redirects are performed.
- Supply your existing HTTPS Client ID Metadata Document URL as `clientID`.
  Publish a document with that exact `client_id`, a `client_name`, your exact
  `redirect_uris`, and `token_endpoint_auth_method: "none"`. This package does
  not fetch, publish, or verify registration of the document. No client secret
  or assertion is sent.
- Redirects must be HTTPS, or HTTP to a loopback IP for a native application.
  Their exact spelling is preserved for the authorization and code exchange.
- Generate a fresh random PKCE verifier (43–128 RFC 7636 characters) and an
  unpredictable state per login. Persist them bound to the initiating user.
  `Authorize` returns an empty string for invalid verifier syntax or empty state.
- The callback handler must validate the returned state against its pending login
  and validate `iss` against the configured issuer **before** calling `Exchange`.
  Callback handling is deliberately outside this API; sending a state is not
  itself callback validation.
- Authorization requests ask for `tentura.read requests.write`. Both code and
  refresh exchanges include the fixed MCP `resource` and public `client_id`.
- Tentura issues a refresh token with its token response; no `offline_access`
  scope is advertised. Offline renewal is an **explicit** `Refresh` operation.
  Persist the rotated pair, including its new refresh token. Neither `Call` nor
  any other method automatically refreshes or retries a failed operation.
- `Revoke` explicitly revokes a token. HTTP 401 on OAuth or MCP returns
  `ErrUnauthorized` (use `errors.Is`). Other transport/protocol failures are
  sanitized, without response bodies, credentials, or remote error messages.
  Context cancellation/deadline errors remain distinguishable.
- `Call` returns tool JSON, not the MCP result envelope. Tool refusals are JSON
  data with a nil Go error; inspect their `code`. Never infer business success
  solely from a nil error. Non-JSON/malformed payloads return a sanitized error.
  Structured JSON retains exact numbers, including integers above 2^53.

## Server shapes observed in source

These are observations from the adjacent server source and its tests, **not a
live-server probe**. All executed Go contract tests use local TLS `httptest`
servers and synthetic credentials.

### Legacy confirmation

`mcp_tool_call.dart`, `AgentOperationAwaitingConfirmation`, returns this payload
through `_result(..., error: true)`:

```json
{
  "code": "confirmation_required",
  "operation_id": "<confirmation ID>",
  "summary": "Confirm the action “<tool title>”.",
  "next_step": "To confirm, repeat this call with the same operation_id and confirm: true."
}
```

The actual MCP envelope has `isError: true` and
`content: [{"type":"text","text":"<JSON-encoded payload above>"}]`.
It **does not** include `structuredContent` for this error. The summary can have
an additional private-text warning prefix. `Call` parses the JSON text and
returns the payload above, unchanged in meaning, with a nil Go error. It never
confirms, resubmits, or changes the caller's arguments. An explicitly authorized
follow-up must repeat the business arguments with the returned `operation_id`
and `confirm: true`.

This also matches the compatibility matrix and
`test/agent/mcp/mcp_confirmation_confirm_id_pg_test.dart`.

### Private Request draft

`mcp_request_writes.dart` registers `tentura_request_draft` with required
`operation_id` and `title`. Optional fields include `description`, `request_id`
(for an in-place edit), timing fields, and editable hero fields. The saved
business result is:

```json
{"request_id":"<saved draft ID>"}
```

A successful MCP envelope supplies that object in `structuredContent` and echoes
it as JSON in text content. `Call` returns the object, not the envelope. The
server's `test/agent/requests/mcp_request_draft_pg_test.dart` checks the ID in
`structuredContent` and verifies that the saved record remains a private draft.
There is no nested `draft` object or publication URL in this result.

## Local verification

Run only this package:

```text
go test ./internal/tentura
```

The tests cover PKCE's RFC example, state/scopes/resource binding, public-client
forms, rotated tokens and expiry, revocation, strict origin validation, rejected
redirects, 401 handling at each handshake stage, sanitized failures, cancellation,
JSON/SSE MCP responses, confirmation JSON, exact structured numbers, malformed
results, and one-shot tool calls even when the server asks for another round.
