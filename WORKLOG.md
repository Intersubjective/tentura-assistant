# Implementation log

## 2026-12-30 — first local version

1. Initialized a standalone Apache-2.0 module on main. Reused the six versions
   from the dependency review, checked the Go toolchain checksum and verified
   module integrity. The assistant has no access to Tentura's database.
2. Used Freehand via Alloy's RTK shim for the Telegram, MCP, PostgreSQL and
   model packages. Each implementation began with focused failing tests.
   Split ownership so each worker could test an independent package.
3. Tested OAuth handoff independently. A stolen or forwarded authorization
   URL cannot finish the connection on a different Telegram account. Tested
   concurrent redemptions, expiration, replacement and cancellation.
4. Wired the chat application around a versioned encrypted state record.
   Added tests covering two users, rotated credentials, update replay,
   approved facts and drafts, stale previews and failed storage writes.
5. Built the command, public client metadata and callback endpoints. Added
   tests for startup configuration, private-chat ordering and shutdown.
6. Had Freehand review the integrated code against Tentura. Added scoped
   continuation cursors, showed privacy warnings, and clarified that
   publishing targets the current version of a draft. The MCP contract
   cannot compare an expected raw revision supplied by this client.
7. Ran a real PostgreSQL restart test with the OpenAI SDK against a local
   HTTP fixture. It reopens persisted approvals under the same key,
   checks isolation between users and verifies that forgetting clears context.
8. Built a non-root container, checked Compose configuration and linted
   the GitHub Actions workflow. The image fails closed without credentials.
9. Used Crapper to split complex functions and Dryer to consolidate provider
   checks. Mutator initially reported six surviving changes in OAuth handoff
   and nine in approvals. Added tests for exact bounds, invalid state,
   refusals and receipts. Rechecking caught all 25 handoff mutations and
   all 70 approval mutations. This mutation check covers those two files.
10. Extended refresh checks to ordinary chat. A revoked refresh no longer
    allows an expired session to send a new prompt to the model.
11. Verified module checksums and formatting, ran go vet and the race-enabled
    Go suite with disposable PostgreSQL, measured statement coverage across
    packages and built the static binary and Docker image. Checked non-root
    startup with missing credentials and networking disabled.
12. The first cross-repository run caught a Dart string escaping error in the
    new harness. Fixed it and ran the Go peer against Tentura's production tool
    registry in a disposable PostgreSQL fixture. The test covered code exchange,
    token rotation, Field and Request search, Activity, saving and reading a
    draft, receiving a confirmation challenge, confirmed publication and
    revocation. The revoked access token received HTTP 401.
