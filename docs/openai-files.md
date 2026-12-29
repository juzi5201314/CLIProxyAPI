# OpenAI Files and Responses

The authenticated Files routes are enabled without a feature flag. The old multimedia.codex-video setting is not needed. The service speaks the [OpenAI Files API](https://developers.openai.com/api/reference/resources/files/) to OpenAI-compatible projects and uses a different upload protocol for direct ChatGPT OAuth.

**The upstream project is shared.** Any authenticated CPA user routed to the same project can list, read, download, or delete its files, including files created outside CPA. Only give CPA keys to users trusted with that access. Files requests require an authenticated client even if the rest of the server permits anonymous use.

| Method | Route | Behavior |
| --- | --- | --- |
| POST | `/v1/files` | Multipart `file` and `purpose`; the public API also accepts `expires_after[anchor]` and `expires_after[seconds]`. |
| GET | `/v1/files` | One project, with `after`, `limit`, `order` and `purpose` query parameters. |
| GET | `/v1/files/{file_id}` | Retrieve upstream file metadata. |
| GET | `/v1/files/{file_id}/content` | Stream bytes, including range responses when supported. |
| POST | `/v1/files/{file_id}/video/view` | [CPA extension](#remote-video-view): read one page of video metadata, images and/or audio as the original uploader. |
| DELETE | `/v1/files/{file_id}` | Delete upstream; a local cache eviction is not a deletion. |

## Example

Use your CPA key, not an upstream key. With an OpenAI project that supports file inputs:

```python
import os
from pathlib import Path
from openai import OpenAI

client = OpenAI(base_url="http://localhost:8317/v1", api_key=os.environ["CPA_API_KEY"])
model = os.environ["CPA_MODEL"]
file = client.files.create(file=Path("report.pdf"), purpose="user_data",
                           extra_headers={"X-CPA-Files-Model": model})
print(client.files.retrieve(file.id))
response = client.responses.create(model=model, input=[{"role": "user", "content": [
    {"type": "input_file", "file_id": file.id},
    {"type": "input_text", "text": "Summarize the report."},
]}])
print(response.output_text)
client.files.delete(file.id)
```

For an upstream supporting Codex audio references:

```sh
curl -sS http://localhost:8317/v1/files \
  -H "Authorization: Bearer $CPA_API_KEY" \
  -H "X-CPA-Files-Provider: codex" \
  -F purpose=user_data -F file=@recording.wav
```

Use the returned ID in the corresponding Responses input content, for example `{"type":"input_audio","file_id":"file_..."}`. Use the content type supported by your actual model; successful file storage does not guarantee native audio or video inference. File-bearing Responses requests to OpenAI-compatible providers use their native Responses endpoint, not Chat Completions translation. The existing non-streaming ChatGPT server-side `video_read` tool can reuse an uploaded video with `input_video_reference` and `execution: "server"`. It is separate from native video input.

## Routing and lifetime

In the API Key Providers editor, enable **Force file purpose to user_data** under **Behavior** for a Codex API key or an OpenAI-compatible provider (all its keys). The matching YAML field is `force-file-purpose-user-data: true`. The default is off. This replaces any supplied upload purpose, including `batch` or `fine-tune`, or adds it if absent. It does not change list filters, other providers, or OAuth. Leave it off if you use the same key for other file purposes.

- Without a hint, CPA schedules one eligible credential. An upload is never replayed on another account. The optional headers `X-CPA-Files-Provider` (e.g. `codex` or an OpenAI-compatible configuration name), `X-CPA-Files-Auth-Kind` (`api_key` or `oauth`), and `X-CPA-Files-Model` narrow scheduling. A model hint is useful before inference in a mixed pool.
- CPA returns the upstream ID. Known IDs, including pagination cursors and Responses references, pin the original credential and project. Conflicting projects or credentials fail rather than combining files. A list without a cursor is a new selection, not a merged listing. Unknown external IDs are sent to one selected project without searching other accounts.
- The process remembers up to 32,768 routing entries. With a configured KV store, uploads and retrieved metadata also persist routing data across restarts, respecting upstream expiration. Without KV, evicted IDs and IDs seen before a restart are treated as external. Use project-specific hints or list the correct project again. The Home dispatcher does not currently provide this affinity and returns an explicit routing error.
- Standard multipart bodies and downloads stream through CPA. Allow for up to 512 MiB per file plus multipart framing. For direct ChatGPT or when the purpose override is enabled, the multipart parser may temporarily spool large uploads to disk for the signed PUT. Temporary data is removed when the request ends. No file library is stored in CPA. Request body logging excludes Files routes.

## Direct ChatGPT OAuth

The [Codex CLI file client](https://github.com/openai/codex/blob/8eb11e410dab255ba2cb9ab4545b73e4805a3e1a/codex-rs/codex-api/src/files.rs) creates a file record, uploads to a signed URL without account credentials, then confirms finalization. CPA maps `purpose=user_data` to this protocol and returns a file object only after confirmation. Other purposes and expiration policies require an upstream with the public Files API. Public API keys and SIWC requests using the OpenAI API use the standard protocol.

ChatGPT does not promise public Files management endpoints. CPA requires a real upstream result for each operation. When the content endpoint is unavailable, CPA can use the signed download URL supplied at finalization for up to five minutes (bounded process memory only, no persistence, no redirect following). The URL is never returned as metadata. A permission error or explicit missing-file response does not trigger this path.

A missing endpoint or unsupported operation returns HTTP 501 with `error.code=upstream_files_unsupported`. File-not-found, validation, permission, and rate-limit failures remain distinct. Files API support does not imply support for the separate multipart Uploads, Batches or Vector Stores APIs.

## Remote video view

`POST /v1/files/{file_id}/video/view` is a **CPA extension**, not OpenAI's [native Responses `video_read` protocol](https://developers.openai.com/api/docs/guides/tools-video-understanding). It makes no inference request. The authorized remote service decodes the video; there is no local FFmpeg requirement, transcription, download fallback or automatic page loop. The older, non-streaming `input_video_reference` bridge is unchanged.

### Upload once and read on demand

Use the same CPA client key for every call. This example requires `curl`, `jq` and a local `clip.mp4`. Set `KIND=api_key` for a Codex key pointing at another CPA. Use a model name registered at every hop; on a video upload the final OAuth hop uses the model hint for connector attribution, not inference.

```sh
set -eu
BASE=${CPA_BASE_URL:-http://localhost:8317/v1}
KIND=${KIND:-oauth}
ID=$(curl -fsS "$BASE/files" \
  -H "Authorization: Bearer $CPA_API_KEY" \
  -H 'X-CPA-Files-Provider: codex' \
  -H "X-CPA-Files-Auth-Kind: $KIND" \
  -H 'X-CPA-Files-Model: gpt-6.3-astra' \
  -F purpose=user_data -F 'file=@clip.mp4;type=video/mp4' | jq -er '.id')

view() {
  curl -fsS "$BASE/files/$ID/video/view" \
    -H "Authorization: Bearer $CPA_API_KEY" \
    -H 'Content-Type: application/json' --data-binary "$1"
}
view '{"modalities":[]}'
view '{"start":5,"end":8,"fps":10,"resolution":720,"modalities":["frames","audio"]}' > page.json
view '{"start":1,"end":2,"fps":1,"resolution":{"width":640,"height":360},"modalities":["frames"]}' > frames.json
view '{"start":2,"end":4,"modalities":["audio"]}' > audio.json
if cursor=$(jq -er '.next_cursor // empty' page.json); then
  view "$(jq -cn --arg cursor "$cursor" '{cursor:$cursor}')" > next.json
fi
```

### Wire contract

Send a JSON object, up to 64 KiB. All fields are optional. Omitting a field leaves the connector default in effect; `null`, duplicate fields, unknown fields, remote URLs and client-supplied source references are not supported.

| Field | Meaning |
| --- | --- |
| `start`, `end` | Finite seconds in `[start, end)`. Start must be nonnegative. If specified, end must exceed start (zero for validation when start is omitted). |
| `fps` | Number in `(0, 60]`. |
| `resolution` | Positive integer short-edge limit, or `{"width":1280,"height":720}`. Each integer is at most 2048. |
| `modalities` | `[]` for metadata only, `["frames"]`, `["audio"]` or both in either order. |
| `cursor` | Nonempty opaque string. Pass back the returned `next_cursor` unchanged for the same file. CPA does not interpret it, fetch a URL, or generate a replacement. Follow any additional continuation instructions from the upstream. |

Example CPA response, **illustrative**, not a captured connector response (base64 abbreviated):

```json
{
  "file_id": "file_example",
  "metadata": {"duration_seconds": 12.5, "has_audio": true},
  "content": [
    {"type":"text", "text":"Frame at 5.12 s"},
    {"type":"image", "mimeType":"image/jpeg", "data":"...", "timestamp_seconds":5.12},
    {"type":"audio", "mimeType":"audio/wav", "data":"...", "start_seconds":5.01}
  ],
  "next_cursor": null
}
```

- `file_id` and the ordered `content` array identify a single page. Media `data` is base64, not a URL. `mime_type` and base64 data URLs are normalized to bare `data` and `mimeType` when a MIME type is present. Do not assume JPEG, WAV, a sampling interval, or even that every requested modality is present. CPA does not synthesize timestamps, sample rates, dimensions, or missing audio. A media request with no requested media, malformed data or unsupported blocks fails rather than producing a partial page or textual analysis.
- `structuredContent`, `sampling`, `pagination`, media hints in `_meta` and descriptive text are retained when available, with private fields filtered. `metadata` uses the upstream metadata object when available, otherwise the metadata in structured content or a JSON object in a text block. Inspect the original blocks as well: the connector can describe timing in text. `next_cursor` is surfaced from explicit page, structured, metadata or JSON text fields when present; absent or null means there is no continuation to send. Never infer a cursor from the last frame.
- **CPA resource limits:** 64 MiB per encoded upstream page (including MCP framing) and outgoing page, 1 MiB for aggregate non-data block fields and per metadata object. These are not advertised OpenAI limits. Each hop buffers and validates one page before writing it. Limit concurrent requests with the existing credential concurrency settings. The bridge's 360-pixel, 12-frame and four-read constraints do not apply. The upstream can still enforce its own limits, permissions and availability. Files routes bypass CPA request-body and response-body logging. Protect saved media and avoid recording it in client or reverse-proxy logs.

### Chained CPA configuration

No new switch is required. Every CPA must support the extension. On the local CPA, use a Codex API key whose value is a **client key of the next CPA**, not the ChatGPT token. Example v8 configuration fragment:

```yaml
config-version: 8
access:
  api-keys: ["replace-with-local-client-key"]
api-keys:
  codex:
    - name: remote-cpa
      base-url: "https://remote-cpa.example.com/v1"
      models:
        - name: gpt-6.3-astra
      keys:
        - api-key: "replace-with-remote-cpa-client-key"
```

Use the Files API root, including any path prefix and `/v1` exactly once. Upload and view use the same configured root. Each hop authenticates its own client and binds the upstream credential, account, project, organization and endpoint. `X-CPA-Files-Provider` and `X-CPA-Files-Auth-Kind` select the local upload route only; the model hint is forwarded on Codex key uploads. Configure the final CPA with an eligible, authorized Codex ChatGPT OAuth account. In a mixed pool, isolate the intended upload route (for example, use a dedicated upstream or configure `X-CPA-Files-Auth-Kind: oauth` in the final key provider's static `headers`). A public OpenAI API key, SIWC public-API route or unrelated compatibility provider is not a substitute for the connector.

Unlike shared Files operations, view requires the **original authenticated uploader at each hop**, checked by a caller hash. Merely listing or retrieving an ID cannot grant access. Use the same route and client identity until deletion or expiry. With no persistent binding, eviction or restart requires a new upload. Entries created before uploader tracking also require a new upload. Do not share a binding store between separate tiers. No credential search, redirect, model fallback or automatic re-upload occurs.

| Status | Meaning |
| --- | --- |
| 400 / 413 | Invalid arguments or file ID / request too large. |
| 401 / 403 / 429 | Authentication, permission or rate limits; no account rotation. |
| 404 `file_not_found` | Missing, deleted, expired, unbound or different caller's file. |
| 409 / 503 | Conflicting or unavailable upload binding, project or credential. |
| 501 `upstream_video_view_unsupported` | Missing extension, unsupported channel or recognized missing MCP tool. This does not imply that native Responses video is unavailable. |
| 502 `video_view_response_too_large` / `upstream_video_view_error` | Request a smaller page, or check for invalid media, mismatched IDs, redirects, transport or connector failures. |

### Client integration (including moc)

Expose a normal client-side function tool for a video in the main session. Bind its file ID in the client rather than accepting a model-supplied URL. Let the model choose the view parameters, execute the POST after receiving a complete tool call, and return the blocks under the same `call_id`. In a compatible Codex `function_call_output.output` array, use `input_text` for descriptions and metadata, `input_image` with `image_url: "data:<mimeType>;base64,<data>"` for images and `input_audio` with the analogous `audio_url` for audio. Carry timing and pagination hints in text alongside the corresponding media. Keep the original order, enforce the receiving model's media limits and continue the existing tool loop. Do not substitute transcripts or send base64 as text. This endpoint neither changes Responses/SSE/WebSocket routing nor guarantees a given model transport accepts inline audio. Separate model requests containing replayed media have their own logging policy.

The reference is [Codex 0.180.0](https://github.com/openai/codex/releases/tag/rust-v0.180.0): [file argument handling](https://github.com/openai/codex/blob/rust-v0.180.0/codex-rs/core/src/mcp_openai_file.rs), [MCP calls](https://github.com/openai/codex/blob/rust-v0.180.0/codex-rs/core/src/mcp_tool_call.rs), [upload attribution](https://github.com/openai/codex/blob/rust-v0.180.0/codex-rs/codex-api/src/files.rs), [media projection](https://github.com/openai/codex/blob/rust-v0.180.0/codex-rs/protocol/src/models/mcp_content.rs) and [tool output](https://github.com/openai/codex/blob/rust-v0.180.0/codex-rs/core/src/tools/context.rs). These describe generic MCP blocks, not a fixed video-specific metadata schema. CPA reuses its `video_understanding.video_view` call with the finalized `sediment://` reference. The connector's live return fields and entitlements have not been verified against a subscription here.
