# OpenAI Files and Responses

The authenticated Files routes are enabled without a feature flag. The old multimedia.codex-video setting is not needed. The service speaks the [OpenAI Files API](https://developers.openai.com/api/reference/resources/files/) to OpenAI-compatible projects and uses a different upload protocol for direct ChatGPT OAuth.

**The upstream project is shared.** Any authenticated CPA user routed to the same project can list, read, download, or delete its files, including files created outside CPA. Only give CPA keys to users trusted with that access. Files requests require an authenticated client even if the rest of the server permits anonymous use.

| Method | Route | Behavior |
| --- | --- | --- |
| POST | `/v1/files` | Multipart `file` and `purpose`; the public API also accepts `expires_after[anchor]` and `expires_after[seconds]`. |
| GET | `/v1/files` | One project, with `after`, `limit`, `order` and `purpose` query parameters. |
| GET | `/v1/files/{file_id}` | Retrieve upstream file metadata. |
| GET | `/v1/files/{file_id}/content` | Stream bytes, including range responses when supported. |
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
