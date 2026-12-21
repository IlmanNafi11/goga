# F3 Client chat completions

What a coding client (opencode, codex, ...) actually uses.

## Sub-features

- `POST /v1/chat/completions` with `Authorization: Bearer <goga key>`:
  - non-stream: the provider's completion relayed as-is (JSON, status 200);
  - stream (`"stream":true`): SSE passthrough, ending with `data: [DONE]`.
- Auth: missing/invalid key → 401 `invalid_api_key`; expired/revoked →
  401 `api_key_expired`.
- No active provider/connection → 503 `no_provider_configured`.
- Failover: on upstream connect error, 401, 429 or 5xx the next connection is
  tried (error-only, max 3 attempts); all failing → 502
  `provider_unavailable`.
- Unsupported path (e.g. `GET /v1/models`) → 404 `unsupported_endpoint`.
- Every authenticated request writes one request-log row (F5).

## How to get to it (user POV)

Point an OpenAI-compatible client's base URL at `http://127.0.0.1:<port>/v1`
with a Goga key as the API key, and send a chat request.

## Driving it with the harness

`.verify/drives/f3-chat.sh` (needs F2's provider):

```sh
curl -H "Authorization: Bearer $KEY" -H 'Content-Type: application/json' \
  -d '{"model":"m","messages":[{"role":"user","content":"hi"}]}' \
  http://127.0.0.1:<port>/v1/chat/completions
curl -N -H "Authorization: Bearer $KEY" -H 'Content-Type: application/json' \
  -d '{"model":"m","messages":[{"role":"user","content":"hi"}],"stream":true}' \
  http://127.0.0.1:<port>/v1/chat/completions
```

Checks: 401 without a key; 200 with `object=chat.completion` and content
`Halo!`; the provider secret never appears in the client response; the stream
has `chat.completion.chunk` events and ends with `data: [DONE]`; `/v1/models`
is 404.

## Gotchas

- The response body is relayed verbatim, so a provider bug shows up as-is.
- A stream that fails mid-way keeps status 200 with an `error_code` in the log
  (that is why the log row, not the status, is the proof).
- The model name is passed through to the provider; the gateway does not
  validate it.
