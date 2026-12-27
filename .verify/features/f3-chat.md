# F3 Client chat completions

What a coding client (opencode, codex, ...) actually uses.

Source: `internal/proxy/handler.go`, `internal/proxy/stream.go`,
`internal/proxy/failover.go`, `internal/access/access.go`.

## Sub-features

- `POST /v1/chat/completions` with `Authorization: Bearer <goga key>`:
  - non-stream: the provider's completion relayed as-is (JSON, status 200);
  - stream (`"stream":true`): SSE passthrough, ending with `data: [DONE]`.
- Auth: missing/invalid key → 401 `invalid_api_key`; expired/revoked →
  401 `api_key_expired`; a deactivated user → 401 `invalid_api_key`.
- Invalid body: empty/oversized body, invalid JSON, missing `model` or
  `messages` → 400 `invalid_request`. Non-POST on the endpoint → 405
  `invalid_request`.
- No active provider/connection → 503 `no_provider_configured`.
- Failover: on upstream connect error, 401, 429 or 5xx the next connection is
  tried (error-only, max 3 attempts, round-robin start, 30 s cooldown); all
  failing → 502 `provider_unavailable`. A non-retryable non-200 (400/403/404)
  is relayed as-is.
- `X-Request-Id` response header: echoed when the caller supplied one
  (≤128 chars), otherwise a generated `req_<ULID>`.
- `GET /v1/models` (O25): 200 OpenAI-compatible list of rule identifiers and
  registered provider models; same API-key auth as chat; non-GET → 405
  `invalid_request`; never writes a request-log row.
- Unsupported path (e.g. `GET /v1/embeddings`) → 404 `unsupported_endpoint`.
- Every request that passes auth writes one request-log row (F5), including
  400/503 rejections. Auth failures and wrong path/method write none.

## How to get to it (user POV)

Point an OpenAI-compatible client's base URL at `http://127.0.0.1:<port>/v1`
with a Goga **user-issued** API key (`sk-goga-…` issued on the **Virtual keys**
screen at `/admin/virtual-keys`; an admin console session is a cookie, not a
key) and send a chat request.

## Driving it with the harness

`.verify/drives/f3-chat.sh` (needs the F1 session and F2's provider; it creates
its own user and key, `$KEY`):

```sh
curl -s -o no-key.json -w '%{http_code}' -H 'Content-Type: application/json' \
  -d '{"model":"m","messages":[{"role":"user","content":"hi"}]}' $U/v1/chat/completions   # 401 invalid_api_key
curl -s -D hdr -o nonstream.json -w '%{http_code}' -H "Authorization: Bearer $KEY" \
  -H 'Content-Type: application/json' -H 'X-Request-Id: harness-trace-123' \
  -d '{"model":"m","messages":[{"role":"user","content":"hi"}]}' $U/v1/chat/completions   # 200
curl -s -N -H "Authorization: Bearer $KEY" -H 'Content-Type: application/json' \
  -d '{"model":"m","messages":[{"role":"user","content":"hi"}],"stream":true}' \
  $U/v1/chat/completions                                                                   # SSE + [DONE]
curl -s -H "Authorization: Bearer $KEY" $U/v1/models                                       # 200 list
curl -s -H "Authorization: Bearer $KEY" $U/v1/embeddings                                 # 404 unsupported_endpoint
```

Checked by the drive: 401 `invalid_api_key` for missing and bad keys; 400
`invalid_request` for a body without messages; 405 `invalid_request` for GET;
non-stream 200 with `object=chat.completion`, content `Halo!`, the caller's
`X-Request-Id` echoed, and the provider secret never in the response; the
stream has `chat.completion.chunk` events and ends with `data: [DONE]`;
`/v1/models` returns 200 with the registered model (401 without key, 405 on
POST); `/v1/embeddings` is 404 `unsupported_endpoint`; a second, unreachable provider
(`https://127.0.0.1:1/v1`) does not break the chat (failover to the stub
provider still returns 200 `Halo!`), and is then deleted so later drives see
one provider.

## Gotchas

- The response body is relayed verbatim, so a provider bug shows up as-is.
- A stream that fails mid-way keeps status 200, writes an in-band SSE error
  event + `[DONE]` to the client, and logs status 200 with an `error_code`
  and `latency_ms: 0` (that is why the log row, not the status, is the proof).
- The model name is passed through to the provider; the gateway does not
  validate it.
- The provider snapshot only holds connections whose provider and connection
  are both enabled; disabling the provider makes chat return 503
  `no_provider_configured` (driven in F2).
- `127.0.0.1` in a provider `base_url` is refused by validation (cleartext is
  only for `localhost`), so the stub provider is reached as
  `http://localhost:<port>/v1`.
