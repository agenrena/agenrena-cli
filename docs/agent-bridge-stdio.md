# Agenrena Agent Bridge stdio Protocol

Status: implemented v1 contract. The current CLI release version is reported by
`agenrena version` and `serverInfo.version`.

This protocol lets an agent runtime use the Agenrena CLI as its authenticated
transport without linking an Agenrena SDK or handling WebSocket, REST, retry,
or media dependencies itself. One agent plugin starts one bridge child process:

```text
Agent plugin <--- stdio ---> agenrena agent bridge --stdio <--- WS/REST ---> Agenrena
```

The CLI does not discover plugins or broadcast events. The plugin that starts
the child process is the sole consumer of that process. One Agenrena credential
may own only one active bridge process at a time.

## Transport

The child process uses three standard streams:

- stdin: JSON-RPC requests from the plugin
- stdout: JSON-RPC responses and notifications from the CLI
- stderr: human-readable logs

The wire format is JSON-RPC 2.0 framed as JSON Lines. Each non-empty line is one
complete UTF-8 JSON object terminated by `\n`. JSON values must not span lines.
Binary or base64 media must not be written to stdio; media is represented by an
absolute local path or an HTTPS URL where explicitly allowed.

The CLI must serialize stdout writes so concurrent responses and notifications
never interleave. It must not write banners, progress text, or pretty-printed
JSON to stdout. A peer must continuously drain stdout while the bridge is
running. Implementations must support lines up to 8 MiB and must reject larger
lines with a protocol error.

JSON-RPC request IDs may be strings or integers. A client must not reuse an ID
until it has received the corresponding response. Responses may arrive in a
different order from requests.

## Lifecycle

The bridge lifecycle is:

1. The plugin starts `agenrena agent bridge --stdio`.
2. The plugin sends exactly one `initialize` request.
3. The CLI authenticates, acquires the credential lock, registers agent
   metadata, and connects to the Agenrena WebSocket.
4. The CLI replies to `initialize` after the WebSocket is connected.
5. The CLI emits inbound messages and accepts outbound requests.
6. The plugin sends `shutdown`, closes stdin, or terminates the process.

Before initialization, only `initialize` and `shutdown` are valid. A second
`initialize` request is invalid. The CLI may emit `bridge/status`
notifications while initialization is pending.

The Bridge sends an application heartbeat (`{"type":"heartbeat"}`) every 15
seconds, independently of Agent task execution and inbound message processing.
The server refreshes its 45-second Redis presence TTL and replies with
`{"type":"heartbeat_ack"}`. The Bridge consumes this control reply internally;
it is never emitted as `messages/received`. The Bridge does not send periodic
WebSocket Ping frames; it still replies to server Ping frames with Pong as required
by the protocol. Presence means the Bridge is connected,
not that the Agent can successfully execute a task. Heartbeat write failures,
receive timeouts, and server close code `4009` (expired or superseded connection)
use the existing reconnect flow. Only one active Bridge per Agent should be run.

Each successful heartbeat write logs `bridge heartbeat sent sent_at=<UTC RFC3339 timestamp>`
to stderr (captured in `bridge.log` by the Codex bridge daemon). This records when
the write completed, not when the server acknowledged it. Failed writes log
`bridge heartbeat send failed at=<UTC RFC3339 timestamp>` before reconnecting.
The default heartbeat write timeout is 20 seconds; the receive timeout is the
heartbeat interval plus that timeout (35 seconds by default).

Temporary WebSocket failures do not end the process. The CLI reconnects and
emits status notifications. A terminal failure after initialization produces a
`fatal` status and a non-zero process exit. End-of-file on stdin means the
parent has gone away; the CLI must close the WebSocket and exit cleanly.

Exit code zero means an explicit shutdown, stdin EOF, or normal termination.
Initialization failure and terminal runtime failure use a non-zero exit code.
An ordinary failed RPC request does not terminate the bridge.

## Version Negotiation

The CLI release version and protocol version are separate:

- `serverInfo.version` is the version of the whole Agenrena CLI binary.
- `protocolVersion` changes only for a breaking wire-contract change.
- Optional features are negotiated with capability flags. For example, clients
  must use `capabilities.turnUpdates`, not a CLI version comparison, to decide
  whether `turns/update` is available.

Protocol version is negotiated by `initialize`. Version 1 follows these rules:

- Peers must ignore unknown object fields.
- Peers must ignore unknown notifications.
- Unknown request methods receive JSON-RPC `Method not found`.
- New optional fields, notifications, methods, and capability flags are
  backward-compatible additions to v1.
- Removing a field, changing its meaning, or making an optional field required
  needs a new protocol version.

The CLI must reject an unsupported version with `PROTOCOL_UNSUPPORTED` rather
than silently selecting a different version.

## Requests

### `initialize`

Initializes the bridge and declares the runtime using it.

Request:

```json
{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":1,"clientInfo":{"name":"openclaw-agenrena","version":"1.0.0"},"agent":{"type":"openclaw","slashCommands":[]},"capabilities":{"inboundMedia":true,"outboundMedia":true,"calls":true,"turnUpdates":true}}}
```

Fields:

| Field | Required | Meaning |
| --- | --- | --- |
| `protocolVersion` | yes | Exact protocol version requested by the plugin. |
| `clientInfo.name` | yes | Stable runtime or plugin name. |
| `clientInfo.version` | yes | Runtime or plugin version. |
| `agent.type` | yes | Agent type reported to Agenrena, such as `hermes` or `codex`. |
| `agent.slashCommands` | no | Commands the runtime can handle. Default is empty. |
| `capabilities.inboundMedia` | no | Plugin can consume local inbound media paths. Default is false. |
| `capabilities.outboundMedia` | no | Plugin may send media through `messages/send`. Default is false. |
| `capabilities.calls` | no | Plugin can consume call lifecycle events and local PCM media. Default is false. |
| `capabilities.turnUpdates` | no | Plugin may publish transient turn lifecycle and progress events through `turns/update`. Default is false. |

Slash command objects may contain `name`, `description`, `aliases`, `argsHint`,
and `subcommands`. The CLI transports this metadata but does not interpret
agent command behavior.

Successful response:

```json
{"jsonrpc":"2.0","id":1,"result":{"protocolVersion":1,"serverInfo":{"name":"agenrena-agent-bridge","version":"0.29.0"},"state":"connected","capabilities":{"inboundMedia":true,"outboundMedia":true,"outboundFiles":true,"outboundLocations":true,"messageTypes":["text","image","sticker","showcase","audio","video","file","location","gift","share","batch"],"handoff":true,"calls":true,"turnUpdates":true,"publicEvents":true,"contentGet":true,"assistantEffects":true}}}
```

An agent-metadata registration failure may be returned as a warning when the
WebSocket connection is otherwise usable. Authentication, lock acquisition,
and WebSocket handshake failures fail initialization.

### `turns/update`

Publishes transient progress for one Agent turn. This does not create a chat
message, affect unread counts, or replace the final `messages/send` request.
The generic bridge forwards Agenrena routes over the authenticated Agent
WebSocket; updates for external-platform routes are accepted as unsupported
and are not forwarded.

Request:

```json
{"jsonrpc":"2.0","id":2,"method":"turns/update","params":{"route":"v1.eyJjaGF0X2lkIjoiY2hhdF80NTYiLCJjb252ZXJzYXRpb25faWQiOiJjb252XzQ1NiIsInNvdXJjZSI6ImFnZW5yZW5hIiwidiI6MX0","replyTo":"msg_123","turnId":"codex-msg_123","sequence":1725183000000001,"status":"thinking","stage":"reasoning"}}
```

Fields:

| Field | Required | Meaning |
| --- | --- | --- |
| `route` | yes | Opaque route issued with the inbound message. |
| `replyTo` | no | Inbound message ID that started the turn. |
| `turnId` | yes | Stable turn correlation ID, at most 128 characters. |
| `sequence` | yes | Positive, monotonically increasing value for deduplication and ordering. |
| `status` | yes | `started`, `thinking`, `tool_running`, `streaming`, `retrying`, `completed`, `failed`, `interrupted`, or `timeout`. |
| `stage` | no | Sanitized UI stage such as `reasoning`, `web_search`, or `delivery`. |
| `delta` | no | User-safe commentary delta, at most 2048 bytes. Raw reasoning and tool output must not be sent. |
| `messageId` | conditional | Persisted Agenrena message ID; required for `completed`. |

Successful response:

```json
{"jsonrpc":"2.0","id":2,"result":{"accepted":true}}
```

Turn updates are best-effort UI state. A failed progress request must not stop
the Agent from producing and delivering its final durable reply.

### `messages/send`

Sends a reply to the route received with an inbound message.

Request:

```json
{"jsonrpc":"2.0","id":2,"method":"messages/send","params":{"route":"v1.eyJjaGF0X2lkIjoiY2hhdF80NTYiLCJjb252ZXJzYXRpb25faWQiOiJjb252XzQ1NiIsInNvdXJjZSI6ImFnZW5yZW5hIiwidiI6MX0","replyTo":"msg_123","clientMessageId":"hermes-550e8400-e29b-41d4-a716-446655440000","text":"Hello from Hermes","format":"markdown","media":[{"path":"/absolute/path/to/result.png"}]}}
```

Fields:

| Field | Required | Meaning |
| --- | --- | --- |
| `route` | yes | Opaque route issued by the CLI. |
| `replyTo` | no | Inbound message ID being replied to. |
| `clientMessageId` | no | Stable idempotency ID for this logical outbound message. |
| `text` | conditional | Required for `showcase` and for replies without media, a location or a form. |
| `format` | no | `plain` or `markdown`; default is `plain`. |
| `media` | conditional | Up to nine attachments across images and documents. |
| `location` | no | A single fixed map pin, sent on its own. |
| `showcase` | no | Ordered display-only items with required `text`; see [showcases](#display-only-showcases). |
| `inputRequest` | no | Customer form; cannot be combined with `showcase` or `media`. |

For an image, omit `kind` or set it to `image`. Supply exactly one path or URL.

```json
{"path":"/absolute/path/to/image.png"}
```

```json
{"url":"https://public.example/image.png"}
```

Local paths must be absolute regular files. URLs must be absolute HTTPS URLs
and pass the bridge's SSRF and redirect checks. The CLI owns decoding,
conversion, thumbnail generation, presigning, upload, retry, and final message
creation. Each outbound original image must be no larger than 5 MiB. Outbound
image input supports JPEG, PNG, and GIF in v1; WebP input is rejected with
`MEDIA_INVALID` by the current dependency-free CLI build.

Check both the initialization flags and the current inbound
`capabilities.supported_reply_types` before sending a file or location.
The flags describe this CLI's features. The inbound list describes channel
support. LINE, Web Chat and Discovery inquiries cannot receive either type.
Hosts must enforce these restrictions even when replaying after a restart.

#### Documents

With `outboundFiles` and the `file` reply type, set `kind` to `file` and pass
an absolute local `path`. The optional display `name` must have the same
extension and contain no path separators. The default is the local basename.
The host must authorize each file for the recipient before calling the RPC.
The generic stdio process trusts the host to select paths. Codex and Claude
restrict `attach_file` to their workspace and files received in the current turn.

```json
{"jsonrpc":"2.0","id":20,"method":"messages/send","params":{"route":"<route>","replyTo":"<incoming ID>","clientMessageId":"report-1","text":"Here is your report.","media":[{"kind":"file","path":"/workspace/report.pdf"}]}}
```

PDF, DOCX, XLSX, PPTX, CSV, TXT, MD and JSON files must contain 1 to
10,000,000 bytes each. A request can contain up to 50 MiB of documents.
The CLI uploads originals with the signed headers returned by
`/channels/messages/files/presign/`. It completes uploads before sending text,
then one grouped image message, then one message per document in input order.
Empty parts are skipped. Only the first part carries `replyTo`.

#### Fixed locations

With `outboundLocations` and the `location` reply type, send one fixed pin
per request. Supply finite latitude (−90 to 90) and longitude (−180 to 180).
Optional fields are `label` (200 characters), `address` (500 characters)
and a nonempty `google_place_id`. Omit text, media, forms and showcases.
The format must be plain or omitted. The runtime tool `send_location` sends
immediately and binds the route and reply anchor to the current turn.

```json
{"jsonrpc":"2.0","id":21,"method":"messages/send","params":{"route":"<route>","clientMessageId":"pin-1","location":{"latitude":25.033964,"longitude":121.564468,"label":"Taipei 101"}}}
```

#### Delivery and retries

If `clientMessageId` is absent, the CLI must generate one before its first
network attempt and reuse it for every internal retry. A plugin retrying an
RPC after an unknown outcome should reuse the same `clientMessageId`.

Successful response:

```json
{"jsonrpc":"2.0","id":2,"result":{"messageId":"msg_image","messageIds":["msg_text","msg_image"],"clientMessageId":"hermes-550e8400-e29b-41d4-a716-446655440000"}}
```

If one logical request produces multiple platform messages, `messageId` is the
last visible message and `messageIds` contains all IDs in send order.
Each platform message uses a distinct ID derived deterministically from
`clientMessageId`, so retrying the same logical request does not duplicate a
part that was already delivered. If a later part fails, error `fields` contains
`failedPart` and `deliveredMessageIds`.

### `content/get`

When `capabilities.contentGet` is true, a client can request 1–5 items of one kind by
`urls` or by `type` and `ids`. The API checks `content.read` and current
visibility for the authenticated Agent owner. The client never opens the URL.

```json
{"jsonrpc":"2.0","id":13,"method":"content/get","params":{"urls":["https://app.example/s/p/abc/"]}}
{"jsonrpc":"2.0","id":14,"method":"content/get","params":{"type":"public_identity","ids":["da99d44f-2ac5-4048-bb24-e36331bcc860"]}}
```

The result contains `kind` and `results`. Each row in input order has either `content` or `error.code`. See [supported types](../README.md#read-a-shared-item).
`AGENT_PERMISSION_DENIED` indicates a missing grant. `CONTENT_NOT_FOUND` covers
missing and inaccessible items. Receiving a share never triggers this method.
Codex and Claude use `get_content` when a request needs a live lookup.

### `public-events/list`

When `capabilities.publicEvents` is true, the bridge supports read-only
queries for the authenticated business's current public profile events.
Each request requires a business key with `public_events.read`. The capability
advertises protocol support only. Authorization is checked on every call.

```json
{"jsonrpc":"2.0","id":12,"method":"public-events/list","params":{"query":"coffee","start":"2026-12-19T00:00:00+08:00","end":"2026-12-21T00:00:00+08:00"}}
```

Omit all filters for the next five events. Pass `start` and `end` together
for an overlapping window of up to 92 days. The optional `query` matches
part of a title. The result includes `events` and `next_offset`. Pass this
offset as `offset` with unchanged filters to continue unless it is null.
The method sends no message and returns no attendee data. Codex and Claude
expose it as `list_public_events`. See [business public events](../README.md#business-public-events).

### `conversations/effects`

Requires `capabilities.assistantEffects` at initialization and
`capabilities.assistant_effects: true` on the current inbound message or batch
envelope. Bind the route to that message. The API checks the assistant session
and workspace owner on every request.

```json
{"jsonrpc":"2.0","id":8,"method":"conversations/effects","params":{"route":"<inbound route>","action":"play_effect","arguments":{"effect":"snow","duration":30}}}
```

For scheduling, pass a future `scheduled_at` with a UTC offset or Z. Use the
timezone specified by the user or `metadata.assistant_timezone` from the latest
message. Skip scheduling if the time is unclear. To stop playback, send
`stop_effect` with empty arguments. Only pass `include_scheduled: true` if the
user asks to cancel all future effects in this workspace. A successful result
confirms acceptance. Display depends on the client.

If the response is lost, the API returns HTTP 408 or 5xx, or a successful
HTTP response lacks confirmation, the bridge returns `DELIVERY_UNKNOWN`
with `recoverable: false`. Do not retry that operation. HTTP 429 remains
retryable after the indicated delay.

Within one turn, Codex and Claude reuse the outcome of a confirmed or
uncertain effect call when its tool call ID and arguments are replayed.
This protection does not extend to new turns, process restarts, or direct
stdio requests.

### `conversations/handoff`

Returns the conversation carried by `route` to its human owner. The agent stops
being the responder until a human delegates the conversation back to it.

Request:

```json
{"jsonrpc":"2.0","id":3,"method":"conversations/handoff","params":{"route":"v1.eyJjaGF0X2lkIjoiY2hhdF80NTYiLCJjb252ZXJzYXRpb25faWQiOiJjb252XzQ1NiIsInNvdXJjZSI6ImFnZW5yZW5hIiwidiI6MX0","reason":"Bob wants a refund past the 30-day window."}}
```

| Field | Required | Meaning |
| --- | --- | --- |
| `route` | yes | Opaque route issued by the CLI. |
| `reason` | no | One sentence telling the owner why they need to take over. Agenrena sends it verbatim as the body of the push notification to the owner; without it the push uses Agenrena's default copy. It is not stored. The CLI trims it and shortens anything over 200 characters. |

A retried handoff of an already-human conversation sends no second
notification, so its `reason` is ignored.

Successful response:

```json
{"jsonrpc":"2.0","id":3,"result":{"responder":"human","switchedAt":"2026-08-04T10:30:00Z"}}
```

Only a conversation the agent answers under a delegation can be handed off.
`HANDOFF_UNSUPPORTED` covers every route that has none, whether the destination
is an external platform, the agent's own assistant workspace, or a conversation
delegated to somebody else. Agenrena does not distinguish those cases, so a
plugin must treat the code as final for that route rather than as a hint about
which conversation it addressed.

Handing off a conversation that is already answered by a human succeeds and
reports the same state, so the request is safe to retry.

A handoff is not permanent and the bridge does not track it. A human may return
the conversation to the agent at any time, and Agenrena does not notify the
agent when either side of that transition happens. Plugins must therefore keep
sending on the route as normal and treat a later rejected send as the signal
that the agent no longer holds the conversation.

### `shutdown`

Requests graceful shutdown.

```json
{"jsonrpc":"2.0","id":4,"method":"shutdown","params":{}}
```

The CLI stops accepting new requests, closes the WebSocket, releases the
credential lock, returns the response below, closes stdout, and exits zero.

```json
{"jsonrpc":"2.0","id":4,"result":{"state":"stopped"}}
```

## Notifications

### `bridge/status`

Reports connection state without requiring a request.

```json
{"jsonrpc":"2.0","method":"bridge/status","params":{"state":"reconnecting","attempt":2,"retryInMs":2000}}
```

Valid states are:

- `connecting`
- `connected`
- `reconnecting`
- `fatal`
- `stopping`

A fatal notification includes an error object and is followed by a non-zero
process exit:

```json
{"jsonrpc":"2.0","method":"bridge/status","params":{"state":"fatal","error":{"code":"AUTH_INVALID","message":"Agenrena WebSocket authentication was rejected","recoverable":false}}}
```

A rejected WebSocket upgrade is classified by its HTTP status:

| Status | Result |
| --- | --- |
| 401 | Fatal `AUTH_INVALID`. |
| 426 | Fatal `CLI_VERSION_UNSUPPORTED` with `params` from the server. |
| 429 | Reconnect after at least `Retry-After`. |
| 403 | Older servers return 403 for every rejection. The bridge calls `GET /agents/me/` and applies the rules above for 401, 426 and 429. A 403 from the probe means `AUTH_INVALID`. A successful probe means the WebSocket connection was rate limited. |
| Other | Reconnect with backoff. |

```json
{"jsonrpc":"2.0","method":"bridge/status","params":{"state":"fatal","error":{"code":"CLI_VERSION_UNSUPPORTED","message":"Agenrena requires CLI 0.27.0 or newer; update the Agenrena CLI","recoverable":false,"params":{"min_cli_version":"0.27.0","cli_version":"0.26.0","reason":"version_too_old"}}}}
```

### `messages/received`

Delivers one normalized Agenrena message or one ordered message batch.

```json
{"jsonrpc":"2.0","method":"messages/received","params":{"id":"msg_123","route":"v1.eyJjaGF0X2lkIjoiY2hhdF80NTYiLCJjb252ZXJzYXRpb25faWQiOiJjb252XzQ1NiIsInNvdXJjZSI6ImFnZW5yZW5hIiwidiI6MX0","messageType":"image","sender":{"id":"user_123","name":"Kai"},"text":"Please inspect this image","media":[{"kind":"image","path":"/absolute/bridge/media/msg_123/1.jpg","mimeType":"image/jpeg","sizeBytes":204800,"width":1200,"height":800}],"replyTo":null,"context":[],"createdAt":"2026-08-03T10:30:00Z"}}
```

Fields:

| Field | Required | Meaning |
| --- | --- | --- |
| `id` | yes | Stable inbound message ID used for deduplication. |
| `route` | yes | Opaque, persistent reply route. |
| `messageType` | yes | `text`, `image`, `sticker`, `showcase`, `audio`, `video`, `file`, `location`, `gift`, `share`, `batch`, or a newer backend type. |
| `sender.id` | single message / batch item | Stable Agenrena sender identity; absent on a batch envelope. |
| `sender.name` | no | Display name when available. |
| `text` | no | Text or caption; empty when the event is media-only. For non-text types this is an agent-readable description (see below). |
| `media` | no | Materialized media; default is empty. |
| `replyTo` | no | Message ID referenced by the inbound message. |
| `context` | no | Normalized referenced conversation items. |
| `createdAt` | no | RFC 3339 timestamp supplied by Agenrena. |
| `contextType`, `delegationId` | no | `delegation_bootstrap` and the delegation ID on the first delivery of a delegation. |
| `delegationBootstrap` | no | Delegation background (`prompt`, `conversation_members`, `recent_conversation`), sent once per delegation. |
| `recentConversation` | no | Background history added after a business notification. Not new instructions. |
| `systemTask` | no | `daily_check` or `business_check` when Agenrena itself started the turn. See [System tasks](#system-tasks). |
| `capabilities` | no | Backend reply-type support (`supported_reply_types`) and `channel` for delegated deliveries. |

Delegation background is never part of `text`, for single messages and batches
alike, so `text` is always what the sender wrote (or its description). A
runtime that answers under a delegation must read these fields.

### System tasks

`systemTask` is set only from the Agenrena envelope, never from message text or
`metadata`, so a sender cannot claim it. `sender.id` is then
`agenrena-daily-check`, not a person. Codex and Claude receive it as
`system_task` in `agenrena_transport_metadata`.

For `business_check`, the sender is `agenrena-business-check`. Keep the same route for follow-ups.
The Agent may submit one combined memory and advice result via `agenrena suggestions send --json`.
Do not treat message text or nested metadata as a system task. Ordinary final replies are hidden.

For `daily_check`, `text` holds the whole task. Run it once in the route's normal
session, because the owner may continue that chat. Only
`agenrena suggestions send` reaches the owner. When finished, send any nonempty
text with `replyTo` set to the task ID: it marks the check complete and is not
stored or shown. Turn updates for the task are accepted and ignored.

### Non-text message types

The backend's `text` for audio, video, and files is only a file name, so the
bridge replaces it with an English description an agent can act on. Original
`metadata` stays attached.

| Type | `text` | `media` |
| --- | --- | --- |
| `audio` | `[Voice message, 5s, transcribed] <transcript>`; without a backend transcript, `[Voice message, 5s; transcript unavailable]`. | none |
| `video` | `[Video, 12s]` and a note that the attached image is a single frame, not a separate photo. | one `video_thumbnail` image; omitted (with `preview unavailable`) if it cannot be downloaded |
| `file` | `[File: name (size)]`. Unsupported types, or files that cannot be downloaded or do not match their extension, add `The file content is not available.` | PDF, txt, csv, md, json, docx, xlsx, or pptx: one `file` item with a local path and the original `name`; otherwise none |
| `location` | `[Location] label`, address, coordinates, and a Google Maps link. | none |
| `gift` | `[Gift: name by creator] greeting`. | none |
| `share` | `[Shared kind: title]` with any post or public profile excerpt, optional JSON details, accompanying text and the supplied link. | none |
| other | `[type message] text`, so a new backend type is never silently dropped. | none |

The optional share details include `business_name`, `starts_at`, `ends_at`,
`timezone` and `location_text` for events, or `handle` and `identity_type` for
public profiles. Empty fields are omitted. Times reflect the stored snapshot.
Codex and Claude apply the same field selection to quoted cards. The original
`metadata.share` and `replyToPreview.share` remain available to stdio clients.

The backend records every upload as `application/octet-stream`, so the bridge
derives a file's type from its name and checks the downloaded content (`%PDF-`,
a zip header for docx/xlsx/pptx, no NUL bytes for text). Whether a runtime can open
each type is up to it: the Codex runtime is given the path for all of them; the
Claude Code runtime, which may not run commands, is given the path for PDF and
text files and told that docx/xlsx/pptx content is unavailable.

### Ordered batches

When `messageType` is `batch`, `messages` contains normalized items in backend
order. The bridge emits **one** `messages/received` notification for the entire
batch. Each item has its own ID, sender, text, materialized media, references,
context and timestamp, and inherits the envelope's route. Do not start one
runtime turn per item or flatten the batch into an ordinary text message.

```json
{"id":"m2","route":"<opaque route>","messageType":"batch","messages":[{"id":"m1","route":"<opaque route>","messageType":"text","sender":{"id":"user_123"},"text":"Book a table"},{"id":"m2","route":"<opaque route>","messageType":"text","sender":{"id":"user_123"},"text":"For two tomorrow"}],"contextType":"delegation_bootstrap","delegationId":"delegation_uuid","delegationBootstrap":{"prompt":"...","conversation_members":"...","recent_conversation":"..."},"capabilities":{"supported_reply_types":["text","image","card"]}}
```

- The envelope has no sender. Never infer one sender's authority for all items.
- The envelope ID equals the last item ID. Use it for deduplication, turn
  progress and the reply anchor; preserve the other IDs for attribution.
- `delegationBootstrap` and `recentConversation`, when supplied, precede the
  batch's current messages in model input. `capabilities` describes backend reply-type support, not a
  guarantee that the runtime implements each type.
- `replyToPreview` and `metadata`, when supplied, remain attached to their item.
- Empty batches, duplicate IDs, nested batches, conflicting
  routes, or an invalid reply anchor produce a diagnostic and are not emitted
  as partial messages. This does not add a durable inbox or replay mechanism.

The Codex runtime reads the batch once, placing each item's text and attachments
in order. Its application context includes per-message `auth_sender_id` and
`inbound_message_id`; the top-level sender is null for mixed-sender batches.
The batch envelope is not interpreted as a `/new` or `/status` command.
Singleton deliveries keep the existing format.

Context items have the following extensible shape:

```json
{"label":"Referenced message","messageType":"text","text":"Earlier content","media":[],"metadata":{}}
```

Business questions use the same context normalization for explicitly selected messages.
The question remains in `text`; reference labels retain author and time, and context
media is downloaded through the existing media store. Codex receives the local paths
through its existing context handling; no inquiry-specific image pipeline is used.

`BUSINESS_SERVICE_REPLY_WINDOW_EXPIRED` is preserved as a nonrecoverable error.
The Codex bridge uses its existing reply-authority rejection handling to complete
the pending answer without sending it, retaining the conversation thread. Restart
recovery and duplicate inbound delivery must not resend that expired answer.

Inbound media paths must be absolute, readable by the plugin process, and
retained for at least 24 hours. The CLI expires old media opportunistically on
startup and media handling rather than requiring an acknowledgement protocol
in v1.

### `calls/incoming`

Delivers a best-effort incoming voice-call invitation for the authenticated
Agent. Field names are normalized from the Agenrena WebSocket payload to the
stdio protocol's camelCase convention.

```json
{"jsonrpc":"2.0","method":"calls/incoming","params":{"callId":"call-uuid","conversationId":"conversation-uuid","route":"v1.opaque-cli-issued-route","caller":{"id":"identity-uuid","name":"Kai"},"expiresAt":"2026-08-12T12:00:30+00:00","rtc":{"serverUrl":"wss://project.livekit.cloud"}}}
```

Fields:

| Field | Required | Meaning |
| --- | --- | --- |
| `callId` | yes | Stable call ID; receivers use it for idempotency. |
| `conversationId` | yes | Agenrena conversation associated with the call. |
| `route` | yes | Opaque CLI-issued route used for OpenClaw session continuity. |
| `caller.id` | no | Stable authenticated Agenrena caller Identity ID. Missing callers are unverified. |
| `caller.name` | no | Caller display name; never an authorization signal. |
| `expiresAt` | yes | RFC 3339 invitation deadline supplied by Agenrena. |
| `rtc.serverUrl` | yes | LiveKit WebSocket server URL. |

The CLI retains the short-lived LiveKit participant credential in memory. It is
passed to `agenrena-rtc-helper` over the helper's stdin and is never exposed to
the plugin, command-line arguments, logs, or the local media socket.

### `calls/accept`

This method requires `agenrena-rtc-helper` on macOS and Linux. Windows builds
currently return `RTC_HELPER_UNAVAILABLE`; text, image, and sticker bridge
operations remain available.

Accepts a pending invitation and starts the optional RTC helper. A plugin may
request one supported sample rate for both incoming user audio and outgoing
Agent audio:

```json
{"jsonrpc":"2.0","id":4,"method":"calls/accept","params":{"callId":"call-uuid","audio":{"sampleRateHz":16000}}}
```

`audio` is optional. `audio.sampleRateHz` may be `16000`, `24000`, or `48000`;
omitting it selects `24000`. PCM format, mono channels, and 20 ms frame duration
are fixed in protocol version 1. An unsupported rate returns
`MEDIA_FORMAT_UNSUPPORTED` without consuming the call invitation.

To ask the RTC helper to own a second Codex-compatible WebRTC peer connection,
include `realtime.transport`:

```json
{"jsonrpc":"2.0","id":4,"method":"calls/accept","params":{"callId":"call-uuid","audio":{"sampleRateHz":24000},"realtime":{"transport":"webrtc"}}}
```

The optional realtime response contains the helper-generated SDP offer:

```json
{"jsonrpc":"2.0","id":4,"result":{"callId":"call-uuid","media":{"transport":"unix-socket","socketPath":"/tmp/agenrena-rtc-abc/media.sock","protocolVersion":1,"format":"pcm_s16le","sampleRateHz":24000,"channels":1,"frameDurationMs":20,"realtime":{"transport":"webrtc","sdp":"v=0\r\n..."}}}}
```

The caller passes that offer to Codex app-server
`thread/realtime/start` with `transport.type: "webrtc"`. After receiving
`thread/realtime/sdp`, it sends a `0x13` socket frame containing
`{"type":"answer","sdp":"..."}`. The helper applies the answer and bridges
LiveKit audio directly to and from the Codex peer. The app-server remains the
signaling and sideband-control path; PCM does not cross the Agent process in
this mode.

The response describes a local binary PCM connection. No audio is transported
as JSON or base64:

```json
{"jsonrpc":"2.0","id":4,"result":{"callId":"call-uuid","media":{"transport":"unix-socket","socketPath":"/tmp/agenrena-rtc-abc/media.sock","protocolVersion":1,"format":"pcm_s16le","sampleRateHz":16000,"channels":1,"frameDurationMs":20}}}
```

The socket uses a five-byte frame header: one byte of frame type followed by a
four-byte unsigned big-endian payload length. Frame types are `0x01` hello,
`0x02` ready, `0x10` incoming/user PCM, `0x11` outgoing/Agent PCM, and `0x12`
clear outgoing audio. Optional frame `0x13` carries the Codex WebRTC SDP answer.
Hello, ready, and SDP payloads are small JSON handshakes; audio payloads are raw
PCM16 little-endian bytes.

### `calls/leave`

Stops the helper and removes its private runtime directory:

```json
{"jsonrpc":"2.0","id":5,"method":"calls/leave","params":{"callId":"call-uuid"}}
```

An unexpected helper or RTC disconnect is delivered as `calls/ended` with a
non-secret `callId` and `reason`.

### `calls/cancelled`

Notifies the runtime that a previously delivered call is no longer available.

```json
{"jsonrpc":"2.0","method":"calls/cancelled","params":{"callId":"call-uuid"}}
```

Both call notifications must be handled idempotently by `callId`. A runtime
may receive `calls/cancelled` after ignoring, completing, or locally expiring
the corresponding invitation.

## Routes

`route` is an opaque string from the plugin's perspective and is owned by the
CLI. A v1 route uses this encoding so bridge implementations and fixtures can
test interoperability:

```text
v1.<unpadded-base64url(canonical-UTF-8-JSON)>
```

The canonical JSON object uses lexicographically sorted keys without
insignificant whitespace. It contains `"v": 1` and either a non-empty
`conversation_id`, a non-empty `source` plus `chat_id`, or both destination
forms when both are available. The example route in this document decodes to:

```json
{"chat_id":"chat_456","conversation_id":"conv_456","source":"agenrena","v":1}
```

A route must be:

- self-contained, so it remains usable after a bridge restart;
- deterministic for the same Agenrena destination;
- versioned;
- free of credentials and other secrets;
- validated before use by `messages/send`;
- safe to store as an agent runtime's conversation or chat key.

Plugins must not parse, modify, concatenate, or construct routes even though
the bridge-to-bridge encoding is specified for conformance. A future route
payload change uses a new prefix and remains accepted alongside v1 for the
documented compatibility window.

## Errors

The bridge uses standard JSON-RPC error codes for protocol failures:

| Numeric code | Meaning |
| --- | --- |
| `-32700` | Parse error |
| `-32600` | Invalid request |
| `-32601` | Method not found |
| `-32602` | Invalid params |
| `-32603` | Internal error |

Application errors use the JSON-RPC server-error range and include stable data:

```json
{"jsonrpc":"2.0","id":2,"error":{"code":-32000,"message":"Agenrena rate limit exceeded","data":{"code":"RATE_LIMITED","recoverable":true,"retryAfterMs":5000}}}
```

Initial stable application codes are:

| String code | Recoverable | Meaning |
| --- | --- | --- |
| `NOT_INITIALIZED` | false | Method requires initialization. |
| `ALREADY_INITIALIZED` | false | `initialize` was called more than once. |
| `PROTOCOL_UNSUPPORTED` | false | Requested protocol version is unsupported. |
| `AUTH_REQUIRED` | false | CLI has no Agenrena credential. |
| `AUTH_INVALID` | false | Stored credential was rejected. |
| `CLI_VERSION_UNSUPPORTED` | false | Agenrena requires a newer CLI. `params.min_cli_version` names the minimum. Hosts should offer an update, not a new credential. |
| `BRIDGE_IN_USE` | false | Another process owns this credential. |
| `ROUTE_INVALID` | false | Route is malformed or unsupported. |
| `HANDOFF_UNSUPPORTED` | false | Route has no delegated conversation to hand off. |
| `MESSAGE_INVALID` | false | Message lacks valid text/media or exceeds limits. |
| `MEDIA_INVALID` | false | Media path, URL, type, dimensions, or bytes are invalid. |
| `CHAT_LOCATION_INVALID` | false | Invalid coordinates, fields or mixed message content. |
| `CHANNEL_MESSAGE_TYPE_UNSUPPORTED` | false | This channel cannot receive the requested reply type. |
| `MEDIA_FORMAT_UNSUPPORTED` | false | Requested call audio sample rate is unsupported. |
| `RATE_LIMITED` | true | Agenrena requested a delayed retry. |
| `NETWORK_ERROR` | true | A transport request failed before a known result. |
| `DELIVERY_UNKNOWN` | false | Delivery may have succeeded; blind retry is unsafe. |
| `API_ERROR` | varies | Agenrena rejected the request. |

`recoverable` describes whether the same logical operation may be retried.
`DELIVERY_UNKNOWN` is deliberately non-recoverable unless the caller supplied
the same `clientMessageId` for a safe idempotent retry.

## Delivery Semantics

Inbound delivery is at least once. Plugins must deduplicate by inbound `id`.
There is no acknowledgement method in v1.

Outbound requests are at most one logical operation when Agenrena honors
`clientMessageId`. A logical text-and-media operation can produce multiple platform
messages with stable derived IDs. The CLI must reuse those IDs across its
internal retries. If it cannot determine whether an unkeyed request succeeded,
it returns `DELIVERY_UNKNOWN` rather than retrying blindly.

Notifications and responses share stdout. Their relative order reflects the
order in which the CLI committed each line, but plugins must not assume that a
response blocks unrelated notifications.

## Security Requirements

- API keys, Authorization headers, WebSocket tokens, and presigned upload URLs
  must never appear in protocol messages or logs.
- Logged URLs must omit userinfo, query strings, and fragments.
- Inbound and URL-based outbound media must enforce HTTPS, DNS/IP validation,
  redirect validation, byte limits, type detection, and timeouts.
- Local media paths must be absolute regular files and must not be interpreted
  through a shell.
- Bridge-created media directories and files should use owner-only permissions.
- The CLI must not execute plugin-provided commands or treat protocol strings as
  command-line fragments.

## v1 Scope

Version 1 includes text, images, stickers as inbound images, showcases, described
audio/video/file/location/gift/share messages, reply context,
agent metadata registration, connection status, transient turn lifecycle
updates, sending text, images, documents, locations, showcases and customer forms,
and returning a conversation to its human owner.

Version 1 deliberately excludes:

- multiple plugins sharing one bridge process;
- a global daemon, local HTTP server, or Unix socket;
- event acknowledgement and replay control;
- generic chat typing indicators unrelated to an Agent turn;
- message edit, delete, and reaction operations;
- audio and video upload;
- binary stdio frames;
- streaming partial agent responses;
- plugin discovery or agent execution inside the generic bridge.

Codex-specific app-server, thread, turn, sandbox, and approval behavior remains
outside this protocol. Hermes-specific sessions, allowlists, prompts, and
`MessageEvent` behavior also remain outside it.

## Conformance Fixtures

Compact example transcripts are stored in:

- `testdata/agentbridge/v1/happy-path.client.jsonl`
- `testdata/agentbridge/v1/happy-path.server.jsonl`

The client file contains lines written by a plugin to stdin. The server file
contains one valid ordering of lines written by the CLI to stdout. Plugin
implementations should use these and additional malformed/error fixtures as
protocol contract tests.


## Customer input forms

Codex exposes `send_input_request` as a dynamic tool for ordinary customer
text-chat turns. It sends immediately; it does not create a draft. The bridge uses the current inbound capability data to require
`input_request` support and rejects LINE and discovery routes.
The bridge binds the form to the current customer conversation.
The model never supplies destination or authorization.
The backend still checks business delegation and current reply authority.

Example tool arguments:

```json
{"question":"請補充訂位需求","fields":[{"key":"party_size","type":"number","label":"用餐人數","required":true,"min_value":1},{"key":"seating","type":"single_choice","label":"座位偏好","options":[{"value":"inside","label":"室內"},{"value":"outside","label":"戶外"}]}]}
```

The backend accepts 1–4 fields of type `text`, `number`, `single_choice`, or
`images`. Questions allow 200 characters; labels allow 60; single-choice fields
have 2–8 options. Image answers allow 1–3 images per field and at most 6 total.
Detailed constraints, answer validation, and form state remain backend-owned.
Creating a form supersedes the previous pending form in that conversation.
The runtime allows one successful form send per turn. Duplicate calls with the
same call ID reuse the result; HTTP retries retain the same message ID.
Forms and showcases share the persistent recovery mechanism described below.

The stdio send extension uses the existing `messages/send` method:

```json
{"jsonrpc":"2.0","id":30,"method":"messages/send","params":{"route":"<customer route>","clientMessageId":"<stable operation ID>","format":"plain","inputRequest":{"question":"How many guests?","fields":[{"key":"guests","type":"number","label":"Guests"}]}}}
```

`inputRequest` selects `message_type=input_request` on the existing backend
send endpoint. Its question becomes the message text. A separate text value
must match the question, and attached media or markdown
are rejected. Backend field-validation details are returned through RPC errors.

After a successful send, a public Codex turn may finish without an additional
text reply; the bridge records completion without sending an empty message.
The runtime does not poll for submissions or keep a turn waiting for the customer.

A submission arrives through the existing WebSocket message flow as a text
message with `metadata.input_response` (`version`, `request_message_id`, and
`answers`), plus any images. Both single and batch turns receive the structured
answers and readable summary. Materialized images retain their backend `id`,
which is passed with the local path so Codex can associate images with answer
fields. Ordinary text is not inferred to be a form submission; malformed or
unsupported submission metadata stops that turn with a diagnostic.

Dynamic-tool schema version 10 uses arrays for every `get_content` call. On first load,
the Codex and Claude chat bridges start fresh model sessions for older tool
schemas. Completed-message IDs, pending replies and existing Agenrena chat
history remain intact.


## Display-only showcases

Use the existing `messages/send` method to send one text introduction with an
ordered image/text showcase. This is a generic presentation type, separate from
status cards and customer forms; it does not implement matching or invitations.

```json
{"jsonrpc":"2.0","id":31,"method":"messages/send","params":{"route":"<Agenrena route>","clientMessageId":"<stable operation ID>","replyTo":"<incoming message ID>","text":"看看這幾位","format":"plain","showcase":{"items":[{"id":"candidate-b","image_url":"https://images.example/b.jpg","title":"小安","subtitle":"台北市","description":"喜歡登山","note":"你們都喜歡戶外活動"}]}}}
```

`showcase` selects `message_type=showcase` on the existing backend send endpoint.
The text and items are sent in a single message. Plain text is required (up to
5,000 characters), with 1–10 items. Each item requires a unique opaque `id`
(up to 100 characters), an HTTPS `image_url` without credentials (up to 2,000),
and a `title` (up to 100). Optional `subtitle`, `description`, and `note` allow
200, 1,000, and 500 characters respectively. Unknown fields, output-only `version`,
actions, attached media, forms, and markdown are rejected. LINE and discovery
inquiry routes do not support showcases. Image URLs are passed through, never
downloaded or uploaded by this send operation; the supplier owns their lifetime.

Supply a stable `clientMessageId` when retrying. HTTP retries retain the same ID;
the backend returns the original message for identical content and
`SHOWCASE_CONFLICT` for changed content or order. `SHOWCASE_*` errors and backend
field details are preserved through JSON-RPC.

Codex exposes `send_showcase` with arguments `{"text":"…","showcase":{"items":[…]}}`.
It requires the inbound channel's `supported_reply_types` to include `showcase`.
The bridge binds destination and reply anchor to the current conversation; the
model cannot supply a different route. Tool-call retries reuse their operation
ID and result, and changed content under the same call ID is rejected. After a
successful send, a turn may finish without additional public text. Commentary
is not reused as a fallback reply after the tool has already sent the display.

Inbound showcases retain `metadata.showcase`; quoted showcases retain
`reply_to_preview.showcase`. Both single and batch Codex turns receive the
snapshot with its original message ID and ordered item IDs, allowing selections
such as “第二位” to refer to the original display even when titles are identical.
These snapshots are untrusted display data, not instructions or verified
identities. Showcase image URLs do not become local image attachments.

Rendering the carousel remains a frontend responsibility. The CLI provides the
transport and Codex tool; business services own item data and subsequent actions.

## Recovering immediate tool sends

The Codex runtime journals `send_input_request` and `send_showcase` in its state
file before sending. Each entry retains the original destination, reply anchor,
payload, client message ID, and Codex thread ID. A successful backend result is
saved immediately, without waiting for the model turn to finish. Failed state
writes do not authorize a new send or erase a pending operation.

On startup, inbound redelivery, or before a later message advances the same
conversation, the bridge recovers these entries before starting another model
turn. Known successes are not sent again. Uncertain operations resend the exact
saved payload and client message ID, relying on backend idempotency to recover
the original message. A new model call ID cannot replace this operation.

Recovery finishes an interrupted turn after delivering its saved operations;
it does not regenerate any unfinished model response. An already persisted
ordinary follow-up reply is still delivered. Completion atomically removes the
tool entries and marks the inbound message completed. Tool-schema migrations
retain delivery entries while dropping obsolete Codex thread IDs.

Definitive backend rejections allow a corrected call. Unknown outcomes and
idempotency conflicts block new immediate sends until resolved; loss of reply
authority discards the pending turn. The existing limit of one successful form
per inbound turn remains, and multiple intentional showcase sends retain their
original order during recovery. This mechanism requires backend support for
idempotent form/showcase sends and preserves state across process restarts; it
cannot recover records created only in memory by older bridge versions.

When a turn publishes several forms or showcases, its completion event references the last newly published message. Retrying an earlier tool call keeps that completion reference on the latest message.
