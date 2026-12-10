# Development and smoke tests

[Installation guide](../README.md) · [Documentation index](README.md)

## Build From Source

From the public source repository root, containing the Agent Makefile:

```bash
make test
make build
make build-helper
make build-media-helper
make test-media-helper
make media-helper-smoke
make media-libvips-runtime-pack
make init
make run
make docker-build
make docker-run
make compose-up
```

Source builds use local development paths by default:

- config: `.local/agent.json`
- state: `.local/state/agent-state.json`
- admin API: `0.0.0.0:8081`
- media API: `0.0.0.0:8082`

`timich-semantic-helper` is the local semantic model runtime helper used to
inspect installed model-pack runtime layouts and execute image/text embedding
commands. Release bundles and Docker images auto-detect the bundled helper when
no explicit helper path is configured.

`timich-media-helper` is the Rust local media processing boundary for image,
video, and media inspection work. The current helper exposes `health --json`,
backend discovery, image rendition generation, and the MP4/MOV poster extraction
command used by local thumbnail generation. Build it with
`make build-media-helper`, run Rust tests with `make test-media-helper`, and run
`make media-helper-smoke` to verify the built helper can render an image through
the configured libvips backend. Set `MEDIA_HELPER_SMOKE_VIDEO=/path/to/video.mp4`
to include poster extraction in the smoke test.

Linux native release bundles build `timich-media-helper` with static Rust
runtime linking by default so the helper can run on NAS hosts without a matching
musl loader. For a standalone Linux/QNAP helper build, use:

```bash
MEDIA_HELPER_RUSTFLAGS="-C target-feature=+crt-static" make build-media-helper
```

Release builders without a local Rust toolchain can build the Linux helper
through Docker:

```bash
DIST_OS=linux DIST_ARCH=amd64 MEDIA_HELPER_DOCKER=1 make build-media-helper
```

Native linux amd64 bundles can include a bundled libvips runtime for local image
thumbnail generation:

```bash
make media-libvips-runtime-pack
make media-libvips-runtime-verify
```

The current libvips runtime builder assembles Alpine `vips-tools` and
`vips-heif` with a wrapper that runs through a bundled musl loader. It has been
smoke-tested on QNAP native for PNG-to-JPEG thumbnail rendering and HEIF loader
availability, but release publication still needs final license/SBOM review for
the Alpine package dependency set.

For ONNX SigLIP 2 model packs, the Agent can manage a long-lived local runtime
process with independent text and image inference sessions. Current SigLIP 2
runtime packs load each session on demand and release it after two idle minutes.
An authenticated search-screen preparation request loads the selected text
session and reads the compact search index concurrently, outside the relay
request. Concurrent requests share the same bounded preparation. A failed ONNX
session load marks the runtime unavailable for 30 seconds before retry. Older installed runtime
packs continue serving embeddings with their existing model-loading behavior.
Update the runtime pack to gain lazy model loading. The image vectors retain
their model and vector-space identities across this runtime update.

To measure first-page search on existing local data, set
`TIMICH_COMPACT_BENCH_DB` to the catalog database, `TIMICH_COMPACT_BENCH_INDEX`
to a published generation file, and `TIMICH_COMPACT_BENCH_MODEL_PORT` to its
running loopback encoder port. Put `TMPDIR` on a volume with room for the
derived file. The benchmark opens the catalog and FP32 file read-only and
performs the migration in its own temporary directory.

```sh
go test ./internal/catalog -run '^$' -bench '^BenchmarkCompactCatalogSearch$' -benchtime=20x -v
```

For media/date searches without keywords, run `BenchmarkCatalogFilterFirstPage`
with `-benchtime=1x` and the catalog database path.

Native bundles auto-detect `semantic-runtime/siglip2-onnx/server.py`
next to `timich-agent`; if a bundle-local `.venv` or `venv` Python is present
under that directory it is used, otherwise the Agent falls back to `python3` on
`PATH`. Override this with `semanticRuntime.onnxRuntime.serverPath`,
`semanticRuntime.onnxRuntime.pythonPath`, or the matching
`TIMICH_AGENT_SEMANTIC_ONNX_*` environment variables. The managed server exports
model-specific helper URLs internally, so installed model migration can keep two
runtime layouts available at the same time.

When a runtime-pack Python includes its own standard library, the Agent sets
`PYTHONHOME` and isolates user site packages before starting `server.py`.
Ordinary `python -m venv` environments are still supported, but they are not
treated as fully bundled Python runtimes unless the standard library is present
inside the environment.

Release registries can also publish platform-specific semantic runtime packs.
The Admin UI installs the recommended pack into Agent-managed state, verifies
its checksum and size, and then prefers that pack's `server.py` and bundled
Python when the ONNX runtime config was auto-detected. This keeps the base Agent
binary small while native/QNAP bundles can still offer a one-click path for the
Python and ONNX Runtime dependencies.

Runtime packs require a non-empty version and a bundled executable
`pythonPath`. A model or runtime replacement is exposed only after the Agent has
run exact text and image embedding probes; runtime replacements are checked
against every installed compatible model layout.

Release builders can create the current-platform runtime pack with:

```bash
make semantic-runtime-pack
```

The target writes a zip artifact, `.sha256`, SPDX JSON SBOM, metadata JSON, and
an optional `.sig` when `SEMANTIC_RUNTIME_PACK_SIGNING_KEY` points to an OpenSSL
RSA signing key. Set `SEMANTIC_RUNTIME_PACK_BASE_URL` to also emit a registry
fragment that can be merged into the semantic model manifest. For release-grade
native/QNAP artifacts, pass a target-platform relocatable Python runtime with
`SEMANTIC_RUNTIME_PACK_PYTHON_RUNTIME_ROOT`; otherwise the builder creates a
development venv from the host Python.

Validate the artifact before publishing:

```bash
make semantic-runtime-pack-validate
```

For release candidates, include the signing public key and require the strict
runtime checks:

```bash
make semantic-runtime-pack-validate \
  SEMANTIC_RUNTIME_PACK_PUBLIC_KEY=/path/to/release-signing-public-key.pem \
  SEMANTIC_RUNTIME_PACK_REQUIRE_SIGNATURE=1 \
  SEMANTIC_RUNTIME_PACK_REQUIRE_BUNDLED_PYTHON=1 \
  SEMANTIC_RUNTIME_PACK_SMOKE_IMPORT=1
```

Host-created development venv packs are only smoke artifacts unless that strict
validation passes on the target platform. The pack builder can carry the macOS
framework Python helper app and standard library for local darwin smoke packs,
but native/QNAP release packs should still use a release-owned relocatable Python
runtime root when possible. QNAP-style older Linux targets should be built from
a manylinux2014-compatible environment with
`SEMANTIC_RUNTIME_PACK_REQUIREMENTS=semantic-runtime/siglip2-onnx/requirements-legacy-linux.txt`;
newer default Linux wheels can validate inside a modern container while still
failing native startup on older NAS glibc/OpenSSL libraries.

Create the recommended SigLIP 2 ONNX model pack from release-owned exported
ONNX files and processor/tokenizer files with:

```bash
make semantic-model-pack \
  SEMANTIC_MODEL_PACK_IMAGE_MODEL=/path/to/image.onnx \
  SEMANTIC_MODEL_PACK_TEXT_MODEL=/path/to/text.onnx \
  SEMANTIC_MODEL_PACK_PROCESSOR_DIR=/path/to/processor \
  SEMANTIC_MODEL_PACK_BASE_URL=https://github.com/OWNER/REPO/releases/download/TAG
```

The target writes the model pack zip, `.sha256`, metadata JSON, SPDX JSON SBOM,
registry fragment, and an optional `.sig` when
`SEMANTIC_MODEL_PACK_SIGNING_KEY` points to an OpenSSL RSA signing key. Validate
the model artifact before merging it into the public registry:

```bash
make semantic-model-pack-validate
```

For signed release candidates, verify with the public key:

```bash
make semantic-model-pack-validate \
  SEMANTIC_MODEL_PACK_PUBLIC_KEY=/path/to/release-signing-public-key.pem \
  SEMANTIC_MODEL_PACK_REQUIRE_SIGNATURE=1
```

After building a model pack and any platform runtime packs, merge their
`timich-semantic-models` fragments into the release registry:

```bash
make semantic-model-registry
```

The target writes `dist/semantic-models.json`. Validate the merged registry
against local model/runtime artifacts before publishing:

```bash
make semantic-release-validate
```

The validator uses the same manifest contract as the Agent consumer and, for a
release bundle, requires installable recommended model and runtime artifacts for
the target platform. It also requires registry, metadata, and extracted model
layout identity to agree on vector space, embedding dimension, input kind, and
runtime; the release linux-amd64 runtime must contain a structurally complete
bundled Python. Public release publication is maintained by the project; source
builds are for local validation and do not publish or modify releases.

Stop a compose run with:

```bash
make compose-down
```

## Developer Smoke Tests

Start a Nearby Link request from the LAN-facing media API:

```bash
curl -s -X POST http://127.0.0.1:8082/v1/nearby-links \
  -H 'Content-Type: application/json' \
  -d '{"deviceName":"Living Room TV","deviceKind":"android_tv"}'
```

Approve the displayed Link Code from the authenticated admin API:

```bash
curl -s -X POST http://127.0.0.1:8081/v1/nearby-links/approve \
  -H "Authorization: Bearer $TIMICH_AGENT_ADMIN_TOKEN" \
  -H 'Content-Type: application/json' \
  -d '{"linkCode":"LINK_CODE"}'
```

Poll the Nearby Link request from the app side until the response includes a
`session` object:

```bash
curl -s -X POST http://127.0.0.1:8082/v1/nearby-links/LINK_ID/poll \
  -H 'Content-Type: application/json' \
  -d '{"pollToken":"POLL_TOKEN"}'
```

If the app leaves the Link Code screen before approval, cancel the request with
the same poll token:

```bash
curl -s -X POST http://127.0.0.1:8082/v1/nearby-links/LINK_ID/cancel \
  -H 'Content-Type: application/json' \
  -d '{"pollToken":"POLL_TOKEN"}'
```

Create a pairing code from the authenticated admin API:

```bash
curl -s -X POST http://127.0.0.1:8081/v1/pairing-sessions \
  -H "Authorization: Bearer $TIMICH_AGENT_ADMIN_TOKEN"
```

The response contains `pairingCode`, `expiresAt`, and optional
`agentBaseURLChoices` for QR/link generation. Choices are limited to the current
Admin UI host or an explicitly configured media host; Docker/container interface
addresses are not listed, and Docker host-side media port mappings are reflected
when Compose passes the published port or LAN address hint. To create a
Universal Link and QR code from a selected Media API URL:

```bash
curl -s -X POST http://127.0.0.1:8081/v1/pairing-links \
  -H "Authorization: Bearer $TIMICH_AGENT_ADMIN_TOKEN" \
  -H 'Content-Type: application/json' \
  -d '{"agentBaseURL":"http://AGENT_LAN_HOST:8082","pairingCode":"PAIRING_CODE"}'
```

Redeem that code from the LAN-facing media API:

```bash
curl -s -X POST http://127.0.0.1:8082/v1/pairing/redeem \
  -H 'Content-Type: application/json' \
  -d '{"pairingCode":"PAIRING_CODE","deviceName":"Test iPhone"}'
```

Use the returned `accessToken` against the first timeline search page:

```bash
curl -s -X POST http://127.0.0.1:8082/v1/assets/search \
  -H 'Authorization: Bearer ACCESS_TOKEN' \
  -H 'Content-Type: application/json' \
  -d '{"collection":{"kind":"timeline"},"page":{"index":0,"size":60}}'
```

Refresh the session with the returned `refreshToken`:

```bash
curl -s -X POST http://127.0.0.1:8082/v1/session/refresh \
  -H 'Content-Type: application/json' \
  -d '{"refreshToken":"REFRESH_TOKEN"}'
```

Remote browsing lets a Timich app browse through the Timich relay when the
device is away from the home network. The local admin API can run a lightweight
readiness check for datasource access and the relay path:

```bash
curl -s -X POST http://127.0.0.1:8081/v1/compatibility-check \
  -H "Authorization: Bearer $TIMICH_AGENT_ADMIN_TOKEN" | jq
```

The check can return `ok`, `warning`, or `failed`. A `warning` is expected
during first-run setup before a device is paired and the agent has registered
its relay credential.

The current check covers:

- remote browsing and relay connection config presence
- relay signing-key state and registration status
- datasource status: Immich metadata reachability or local filesystem datasource
  configuration
- relay server `/version` reachability
- gRPC control-plane hello/ack round trip once relay credentials are registered

Example static demo config:

```json
{
  "agentName": "Timich Demo Agent",
  "adminListenAddress": "127.0.0.1:8081",
  "mediaListenAddress": "127.0.0.1:8082",
  "dataDir": "state",
  "remoteBrowsing": {
    "enabled": true,
    "serverURL": "https://timich.runo.jp"
  },
  "datasources": [
    {
      "id": "static-demo",
      "kind": "static_demo",
      "url": "/opt/timich/static-demo-bundle",
      "name": "Static Demo",
      "enabled": true
    }
  ]
}
```

The static demo bundle is generated from original photos/videos and contains a
`manifest.json` plus per-asset preview, detail-preview, and original files. From
the source tree, generate a 120-item bundle with:

```bash
go run ./cmd/timich-static-demo-bundle \
  --input /path/to/original-samples \
  --output /path/to/static-demo-bundle \
  --count 120
```

The generator places image assets before video assets so a first-page Remote
Browsing activation can show a full page of photos while the second page still
includes video fixtures. Generated image originals are capped to a reasonable
test size and are re-encoded as JPEG; video originals are copied through with
generated poster previews.
