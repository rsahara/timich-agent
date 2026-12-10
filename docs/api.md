# Admin and Media APIs

[Installation guide](../README.md) · [Documentation index](README.md)

The Admin API requires the admin bearer token except for `/healthz`,
`/readyz`, `/version`, and first-run token setup. See the
[OpenAPI contracts](https://github.com/rsahara/timich-agent/tree/main/packages/contracts/openapi)
for request and response schemas.

## Admin API

- `GET http://AGENT_LAN_HOST:8081/`
- `GET http://AGENT_LAN_HOST:8081/healthz`
- `GET http://AGENT_LAN_HOST:8081/readyz`
- `GET http://AGENT_LAN_HOST:8081/version`
- `GET http://AGENT_LAN_HOST:8081/status`
- `GET http://AGENT_LAN_HOST:8081/config`
- `POST http://AGENT_LAN_HOST:8081/setup-admin-token`
- `GET http://AGENT_LAN_HOST:8081/v1/datasources`
- `POST http://AGENT_LAN_HOST:8081/v1/datasources`
- `GET http://AGENT_LAN_HOST:8081/v1/datasource/primary`
- `PUT http://AGENT_LAN_HOST:8081/v1/datasource/primary`
- `POST http://AGENT_LAN_HOST:8081/v1/datasource/primary/check`
- `GET http://AGENT_LAN_HOST:8081/v1/datasources/indexing`
- `GET http://AGENT_LAN_HOST:8081/v1/datasources/indexing?refresh=1`
- `POST http://AGENT_LAN_HOST:8081/v1/datasources/indexing/run`
- `GET http://AGENT_LAN_HOST:8081/v1/catalog/dedup/status`
- `POST http://AGENT_LAN_HOST:8081/v1/catalog/dedup/repair`
- `GET http://AGENT_LAN_HOST:8081/v1/datasources/local/scan`
- `POST http://AGENT_LAN_HOST:8081/v1/datasources/local/scan`
- `GET http://AGENT_LAN_HOST:8081/v1/datasources/local/phase0-diagnostics.csv`
  - Streams discovery rows. A full download may take longer for large libraries.
- `GET http://AGENT_LAN_HOST:8081/v1/datasources/local/failure-diagnostics.csv`
  - Use `root_key` and `relative_path` to locate affected files. Thumbnail
    failures include one row per active path in the configured root. Rows
    for the same asset share an `asset_id`, so the CSV can list more paths than
    the Thumbnails failure count in Tasks.
- `GET http://AGENT_LAN_HOST:8081/v1/datasources/embeddings/failures.csv`
- `POST http://AGENT_LAN_HOST:8081/v1/datasources/embeddings/retry-failed`
- `POST http://AGENT_LAN_HOST:8081/v1/datasources/local/metadata/repair`
  - Requeues failed Local metadata jobs and active Local videos whose duration
    is still missing. The JSON response separates `failedQueued`,
    `videoDurationQueued`, and `videoDurationSkipped`; workers process queued
    items asynchronously. The queued categories are disjoint, so a failed job
    for a missing-duration video is counted only as duration work. Skipped
    videos indicate unavailable inspection capability; their failed jobs remain
    failed instead of entering a guaranteed retry loop, without blocking repair
    of unrelated failed metadata.
- `POST http://AGENT_LAN_HOST:8081/v1/datasources/local/thumbnails/repair`
- `POST http://AGENT_LAN_HOST:8081/v1/datasources/local/embeddings/repair`
- `GET http://AGENT_LAN_HOST:8081/v1/workers`
- `PUT http://AGENT_LAN_HOST:8081/v1/workers`
  - `heavyTaskWorkers: null` or omitted uses `max(1, logical CPU count / 2)` background workers.
  - `heavyTaskWorkers: 0` pauses heavyweight background metadata, thumbnail, video preview, content-verification, and semantic embedding work while keeping discovery/status checks available.
  - Positive values set a fixed background worker limit.
- `GET http://AGENT_LAN_HOST:8081/v1/system/resources`
- `GET http://AGENT_LAN_HOST:8081/v1/semantic-models`
- `GET http://AGENT_LAN_HOST:8081/v1/semantic-install-job`
- `POST http://AGENT_LAN_HOST:8081/v1/semantic-models/install`
- `POST http://AGENT_LAN_HOST:8081/v1/semantic-models/activate`
- `POST http://AGENT_LAN_HOST:8081/v1/semantic-models/uninstall`
- `POST http://AGENT_LAN_HOST:8081/v1/semantic-models/recommended/install`
- `POST http://AGENT_LAN_HOST:8081/v1/semantic-runtime-packs/recommended/install`
- `POST http://AGENT_LAN_HOST:8081/v1/semantic-models/search/enable`
- `POST http://AGENT_LAN_HOST:8081/v1/semantic-indexing/run`
- `GET http://AGENT_LAN_HOST:8081/v1/nearby-links`
- `POST http://AGENT_LAN_HOST:8081/v1/nearby-links/approve`
- `POST http://AGENT_LAN_HOST:8081/v1/nearby-links/{linkID}/deny`
- `POST http://AGENT_LAN_HOST:8081/v1/pairing-sessions`
- `POST http://AGENT_LAN_HOST:8081/v1/pairing-links`
- `POST http://AGENT_LAN_HOST:8081/v1/compatibility-check`
- `GET http://AGENT_LAN_HOST:8081/v1/update-check`
- `POST http://AGENT_LAN_HOST:8081/v1/restart`
- `GET http://AGENT_LAN_HOST:8081/v1/uploads/roots`
- `GET http://AGENT_LAN_HOST:8081/v1/devices`
- `DELETE http://AGENT_LAN_HOST:8081/v1/devices/{deviceID}`
- `GET http://AGENT_LAN_HOST:8081/v1/devices/{deviceID}/upload-policy`
- `PUT http://AGENT_LAN_HOST:8081/v1/devices/{deviceID}/upload-policy`
- `POST http://AGENT_LAN_HOST:8081/v1/devices/{deviceID}/upload-reset`

Semantic model and runtime-pack install requests return `202 Accepted` and run
as Agent-side background jobs. Poll `GET /v1/semantic-install-job` for the
current or latest install state; the Admin UI does this automatically so a page
navigation does not cancel the download/checksum/install work.

## Media API

- `GET http://AGENT_LAN_HOST:8082/healthz`
- `GET http://AGENT_LAN_HOST:8082/version`
- `GET http://AGENT_LAN_HOST:8082/v1/info`
- `POST http://AGENT_LAN_HOST:8082/v1/nearby-links`
- `POST http://AGENT_LAN_HOST:8082/v1/nearby-links/{linkID}/cancel`
- `POST http://AGENT_LAN_HOST:8082/v1/nearby-links/{linkID}/poll`
- `POST http://AGENT_LAN_HOST:8082/v1/pairing/redeem`
- `GET http://AGENT_LAN_HOST:8082/v1/session/validate`
- `POST http://AGENT_LAN_HOST:8082/v1/session/refresh`
- `POST http://AGENT_LAN_HOST:8082/v1/assets/search`
- `GET http://AGENT_LAN_HOST:8082/v1/assets/search/capabilities`
- `POST http://AGENT_LAN_HOST:8082/v1/assets/search/prepare`
- `GET http://AGENT_LAN_HOST:8082/v1/uploads/me`
- `POST http://AGENT_LAN_HOST:8082/v1/uploads/sessions`
- `GET http://AGENT_LAN_HOST:8082/v1/uploads/sessions/{uploadID}`
- `PUT http://AGENT_LAN_HOST:8082/v1/uploads/sessions/{uploadID}/chunk`
- `POST http://AGENT_LAN_HOST:8082/v1/uploads/sessions/{uploadID}/complete`
- `POST http://AGENT_LAN_HOST:8082/v1/uploads/sessions/{uploadID}/abort`
- `GET http://AGENT_LAN_HOST:8082/v1/assets/{assetID}/preview`
- `GET http://AGENT_LAN_HOST:8082/v1/assets/{assetID}/detail_preview`
- `GET http://AGENT_LAN_HOST:8082/v1/assets/{assetID}/original`

A search client can send an authenticated, empty `POST /v1/assets/search/prepare`
to start loading the text model and index. The Agent acknowledges the request with
HTTP 202. Browsing and searching can continue while preparation runs. On Reach,
this operation requires full browsing access.

A client can make a refresh safe to retry by sending `X-Timich-Refresh-Key`
with its first request and every retry on LAN or Reach. Use 32 secret bytes
encoded in standard Base64, unique to the source refresh token and available
after a restart. Keep this header out of logs. Repeating the request returns
the same current refresh token and expiry, with a fresh access token for the
requested route. A subsequent rotation, expiry, or device revocation ends replay.
For Reach, include the paired `agentId` in the request body on every attempt
so the relay can still route the request if the original token's route has expired.

`/v1/info` is intentionally a minimal unauthenticated compatibility response;
datasource names, source keys, upstream URLs, and token state are available only
through the authenticated Admin API.

When you call the admin API from the agent host, export the saved admin token:

```bash
export TIMICH_AGENT_ADMIN_TOKEN="$(jq -r .adminToken .local/state/agent-state.json)"
curl -s http://127.0.0.1:8081/status \
  -H "Authorization: Bearer $TIMICH_AGENT_ADMIN_TOKEN"
```
