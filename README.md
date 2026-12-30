# Tentura Assistant

A private Telegram chat for finding people and organizing Requests in Tentura.
Each Telegram user authorizes their own Tentura account. The assistant uses
Tentura's public MCP interface and keeps its own small encrypted PostgreSQL store.

Try “Who in my circle has worked with solar panels?”, “What needs my attention?”,
“Remember that I am building a house in Portugal”, or “Draft a Request for help
with the roof”. The model is prompted to use your language. Bot controls are in
English. Use a private Telegram chat. The bot accepts text, photos and optional voice notes.

## Voice notes and concurrency

To enable voice, set both `CLOUDFLARE_ACCOUNT_ID` and `CLOUDFLARE_API_TOKEN`
in the service environment and recreate the assistant container. Use the
[Workers AI token template](https://developers.cloudflare.com/workers-ai/get-started/rest-api/)
scoped to the intended account. Leave both blank to disable voice.

After connecting, send a Telegram Ogg Opus voice note (up to 5 minutes
according to Telegram and 5 MiB). You can also dictate instructions after
sending photos. The assistant sends the audio directly to Cloudflare Workers AI
Whisper Large V3 Turbo for automatic language detection and transcription.
It keeps audio in memory only. The transcript appears in Telegram and follows
the usual model and chat history rules. Check names and numbers before
approving actions. Voice cannot invoke slash commands or press approval buttons.
Transcription attempts count toward the hourly question limit even on failure
and replace pending approvals. Transcripts over 8192 UTF-8 bytes require a
shorter message. Logs include reported audio seconds, elapsed milliseconds,
HTTP status and outcome.

One polling replica runs up to eight chats concurrently, including at most
four voice turns. Messages, albums and buttons stay ordered within a chat.
The in-memory backlog holds up to 128 events before applying backpressure.
Queued turns can be lost on restart. The 90-second turn timeout starts on
dispatch and includes the transcription call (up to 30 seconds).

## Request photos

Send one photo or a Telegram album with a caption such as “Add these to my
garden Request and use the first as its cover.” Without a caption, send
instructions within ten minutes. A new album replaces the previous selection.
Send JPEGs as Telegram photos, up to 5 MiB each. Documents, file pinning,
people’s avatars and image interpretation are outside this version.

Check the Request title, ID, count and cover number before approving.
The bot downloads the files only after approval. Tentura may then ask for
another confirmation. Appending preserves existing photos and their order.
Without a cover choice, Tentura keeps the current cover or selects the first
new photo if none exists. The limit is ten photos including private uploads.
Interrupting or cancelling after staging can leave private uploads that
count toward this limit.

After a search, the bot tries to show photo covers for up to five distinct
visible Requests with their titles. It sends the text first. Symbol covers,
missing images and unavailable previews are skipped. Telegram receives
copies of the photos it displays. The model receives captions and the
number of photos, never image bytes or Telegram file IDs. File references
are stored in the encrypted chat state and expire for use after ten minutes.
Use `/clear` to discard the local selection and pending approvals.

Deploy Tentura with `tentura_request_cover`, `tentura_request_media_append`
and the author’s `media.canAppendPhotos` flag in `tentura_request_state`.
Older servers retain text search. The assistant will decline uploads when
it cannot verify append support.

## Run with Docker Compose

You need a dedicated Telegram bot token, a reachable Tentura instance, a Chat
Completions provider with strict function calling, and a public HTTPS origin
for this service. Use one bot token and one polling replica per database.
Remove any existing Telegram webhook before starting polling.

1. Copy `.env.example` to `.env` and restrict it with `chmod 600 .env`.
   Set the API credentials, model name and origins. Use origins without a
   trailing slash or path. The model URL includes the API path, usually `/v1`.
2. Generate `STATE_KEY` with `openssl rand -base64 32` and `POSTGRES_PASSWORD`
   with `openssl rand -hex 32`. Back up the key separately. Keep both stable.
3. Route your public HTTPS host to `127.0.0.1:8081`. Serve
   `/oauth/client.json` and `/oauth/callback` unchanged. Disable query-string
   logging and caching on the callback at every proxy. The metadata document
   must be public and fetchable by Tentura.
4. Run `docker compose up -d --build`. The app migrates its own database at
   startup. `curl -fsS http://127.0.0.1:8081/healthz` checks HTTP liveness.
5. Send `/start` to the bot, sign in at Tentura, review the access grant and
   return to the **same Telegram account** via the browser button. Press
   Start if prompted. Do not forward the link. Choose confirmation of all
   outward actions in Tentura for a second approval before publication.

Compose uses a dedicated PostgreSQL volume. For an existing database, run
the binary with exported variables from the example and `DATABASE_URL`
instead of `POSTGRES_PASSWORD`. Give the application its own database and
migration rights. Use TLS for remote databases. `LISTEN_ADDR` defaults to
`127.0.0.1:8081`. The callback server expects TLS termination at the proxy.

## Run alongside Tentura

On pushes to `main`, CI publishes the tested Linux amd64 image to
`ghcr.io/intersubjective/tentura-assistant` with `sha-<full commit SHA>` and
`latest` tags. Set `ASSISTANT_IMAGE` to the full image name with a digest
for a reproducible deployment. Keep one polling replica across server upgrades.

Use [compose.tentura.yaml](compose.tentura.yaml) as an overlay on Tentura's
production Compose project. Enable Tentura's MCP and OAuth routes with
`AGENT_API_ENABLED=true`. The assistant reaches PostgreSQL on the internal
backend network and external HTTPS services on the frontend network. It
publishes no host ports. The standalone Compose instructions above are
independent of this setup.

1. In the existing cluster, open an administrative psql session with
   `docker compose -f compose.prod.yaml exec postgres psql -U postgres`.
   Run once, entering a fresh URL-safe password at the prompt.

   ```sql
   CREATE ROLE tentura_assistant LOGIN;
   \password tentura_assistant
   CREATE DATABASE tentura_assistant OWNER tentura_assistant;
   REVOKE ALL ON DATABASE tentura_assistant FROM PUBLIC;
   ```

   Give this login no grants on Tentura's data. Check any existing grants
   to PUBLIC in other databases, since a separate database alone does
   not prevent access through those grants.
2. Create a private file `/etc/tentura/assistant.env` (mode 0600) from
   `.env.example`. Fill the bot, origin, model and state key settings as
   above. Replace the entire `POSTGRES_PASSWORD` line with the following,
   substituting the assistant role password.

   ```dotenv
   DATABASE_URL=postgres://tentura_assistant:PASSWORD@postgres:5432/tentura_assistant?sslmode=disable
   ```

3. Merge the overlay's `services.assistant` entry into the deployment's
   `compose.override.yaml`. If that file does not exist, copy the overlay
   there. Tentura's deploy script preserves this file and replaces
   `compose.prod.yaml`. Run from the deployment directory.

   ```sh
   docker compose -f compose.prod.yaml -f compose.override.yaml pull assistant
   docker compose -f compose.prod.yaml -f compose.override.yaml up -d --no-deps assistant
   ```

4. Route the assistant's dedicated HTTPS hostname through the existing
   proxy to `assistant:8081` with the callback protections above. Check
   `/healthz` after startup. Include the assistant database in backups
   and keep a separate backup of `STATE_KEY`.

## What gets saved

| Command | Effect |
|---|---|
| `/connect` | Start a new connection when disconnected |
| `/memory` | List up to 16 explicitly approved facts |
| `/forget N` or `/forget all` | Remove facts and clear recent context and pending approval |
| `/clear` | Clear recent context and pending approval, keep saved facts |
| `/disconnect` | Erase local chat, facts and credentials and attempt token revocation |
| `/help` | Show available controls |

The bot retains up to 16 recent conversation entries. The model receives at
most 12 clipped entries and 16 facts. Raw tool traces are excluded from history.
Chat answers may still include quotes or personal information. Telegram and
the model provider have separate retention policies. Deletion here cannot
erase their copies, already published content, logs held by third parties or
old database backups. Review the provider's data policy before inviting users.

## How actions work

- The bot verifies the sender and private chat, deduplicates update IDs for
  seven days and serializes turns per user. PostgreSQL stores authenticated
  ciphertext bound to the Telegram ID and state version. Telegram IDs,
  versions, update IDs and claim times remain visible in the database.
- OAuth uses a public client metadata document, authorization code with S256
  PKCE and scopes `tentura.read requests.write`. A one-use browser nonce binds
  completion to the originating chat. Pending sign-ins expire in ten minutes
  and are lost on restart. Refresh tokens rotate before reuse.
- The [model gate](internal/agent/README.md) exposes six read operations and
  a bounded next-page action. It rejects undeclared fields and unrecognized
  tools. Search results and memories are untrusted. They can still bias a
  reply or a proposed action. Inspect content before approving it.
- A model proposal never directly writes. The application asks before
  remembering a fact, uploading photos, saving a private Request draft,
  and publishing that draft. A new question replaces the previous pending action. Only a
  matching Telegram button works, once, within ten minutes. Server challenges
  require another button and display the server's reason.
- Publication targets the **current draft by ID**. The app checks visible
  title and description again. Tentura's public read returns sanitized text
  and publication accepts no expected revision. Concurrent edits or changes
  hidden by sanitization can still be included. If editing elsewhere,
  cancel and finish in Tentura. Cancelling publication keeps the private draft.
- A crash or network failure can lose an in-flight turn or its response.
  A button is consumed before a write. Check Tentura before repeating an
  uncertain operation. The bot does not retry writes automatically.
- Each connected chat gets 30 model requests per hour, each with at most six
  completions. This is a usage guard, not a billing cap. Reconnecting resets
  it. Set an account spending limit at your provider for a public deployment.

## Development

Use Go 1.27.5 or newer. The first three commands need no API keys.

```sh
go mod verify
go vet ./...
go test -race -count=1 ./...
go build ./cmd/assistant
```

Set `TEST_DATABASE_URL` to a disposable PostgreSQL URL with permission to
create schemas to include the storage and restart tests. Each test drops its
own schema. CI enables these tests. The ordinary suite uses local HTTP fixtures
for Telegram, MCP and Chat Completions.

For a real server contract test, keep a configured Tentura checkout at
`../tentura` with Dart dependencies and its test PostgreSQL running. Run
`integration/run.sh`. It compiles a Go test peer, queues through Tentura's
test wrapper and uses a disposable database. The fixture supplies an approved
test code and client ID. It stages two JPEGs, confirms the append and checks
the cover bytes. Use `TENTURA_DIR` to select another worktree. Public DNS, live Telegram, paid completions and the
browser consent UI are outside this test.

See [transport details](internal/tentura/README.md) and [implementation log](WORKLOG.md).
Licensed under [Apache-2.0](LICENSE).
