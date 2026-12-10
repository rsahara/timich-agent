# Operations, updates and troubleshooting

[Installation guide](../README.md) · [Documentation index](README.md)

## Running Modes

### Docker Compose

Compose runs use `restart: unless-stopped`, publish the admin and media APIs on
host ports `8081` and `8082`, and mount `.local` into the container.
`compose.local-media.example.yaml` is the opt-in read-only host-media mount; the
base Compose file never exposes an arbitrary host directory.

Common `.env` settings:

```dotenv
TIMICH_AGENT_NAME="Timich Agent"
TIMICH_AGENT_DEVICE_LIMIT=32
TIMICH_AGENT_APP_LINK_BASE_URL=https://link.timich.runo.jp
TIMICH_AGENT_REMOTE_BROWSING_ENABLED=true
# Optional IANA timezone for agent-local dates; empty uses container/process time.
# TIMICH_AGENT_TIMEZONE=Asia/Tokyo
TIMICH_AGENT_ADMIN_PORT=8081
TIMICH_AGENT_MEDIA_PORT=8082
# TIMICH_AGENT_MEDIA_PUBLISHED_ADDR=10.0.111.128:18082
# Host path used only after copying compose.local-media.example.yaml.
# TIMICH_AGENT_LOCAL_MEDIA_HOST_PATH=/share/Photos
# Optional shared budget for heavy background work. Empty or omitted uses max(1, logical CPU count / 2); 0 pauses heavy work.
# TIMICH_AGENT_HEAVY_TASK_WORKERS=1
# Optional alternate update/model registries for testing or mirroring.
# TIMICH_AGENT_UPDATE_MANIFEST_URL=https://example.invalid/agent-update-manifest.json
# TIMICH_AGENT_SEMANTIC_MODEL_MANIFEST_URL=https://example.invalid/semantic-models.json
# Optional Rust media helper path for native image/video runtime health.
# Native bundles auto-detect timich-media-helper next to timich-agent when included.
# TIMICH_AGENT_MEDIA_HELPER_PATH=/usr/local/bin/timich-media-helper
# Optional libvips executable path override for local filesystem thumbnails.
# Native bundles auto-detect media-runtime/libvips/bin/vips when included.
# Docker images find /usr/bin/vips on PATH when this is omitted.
# TIMICH_AGENT_VIPS_PATH=/usr/bin/vips
# Optional ffmpeg executable path override for local MP4/MOV poster thumbnails.
# Native bundles auto-detect media-runtime/ffmpeg/bin/ffmpeg when included.
# Docker images find /usr/bin/ffmpeg on PATH when this is omitted.
# TIMICH_AGENT_FFMPEG_PATH=/usr/bin/ffmpeg
```

For Docker Compose installs, keep the agent's in-container listen addresses at
their defaults and restrict exposure with host-side port publishing. In a
release-bundle or source `.env`, use `TIMICH_AGENT_ADMIN_PORT=127.0.0.1:8081`
and `TIMICH_AGENT_MEDIA_PORT=127.0.0.1:8082` to publish both APIs only on the
agent host. In a custom Compose file, the equivalent `ports` entries are
`127.0.0.1:8081:8081` and `127.0.0.1:8082:8082`.

QR/link pairing does not require a startup setting. Create a pairing code first,
then use the Admin UI URL selector to choose or enter the phone-reachable Media
API URL, for example `http://192.168.1.20:8082`. Compose passes
`TIMICH_AGENT_MEDIA_PUBLISHED_ADDR` into the agent as a QR candidate hint when
set, and otherwise falls back to `TIMICH_AGENT_MEDIA_PORT`. Changing the
host-side media port to `18082` makes the Admin UI offer
`http://AGENT_LAN_HOST:18082`. Loopback-only host publishing does not create a
QR candidate. Set `TIMICH_AGENT_MEDIA_PUBLISHED_ADDR` when the automatic port
hint is not the URL phones should use, for example a host-side port such as
`18082` or a LAN address such as `10.0.111.128:18082`.

Immich installs can copy the bundled network override when Immich runs in its
own Compose project. Local-only installs omit it. The default
override joins the Agent to Immich's standard `immich_default` network so this
datasource URL works in the Admin UI:

```text
http://immich_server:2283
```

If your Immich Compose project uses a different external network name, edit
`compose.immich-network.yaml` after copying it. If Immich runs directly on the
host instead of Docker, omit the `compose.immich-network.yaml` file from compose
commands and use a host or LAN URL that the Agent container can reach.

Do not use `localhost` or `127.0.0.1` for a Docker-hosted Immich datasource
unless Immich is running inside the same container. Inside Docker, those names
refer to the Agent container itself.

Set `TIMICH_AGENT_REMOTE_BROWSING_ENABLED=false` before starting compose if you
want the agent to stay local-only.

Stop and start the service with the same compose file list you used at first
run. For the common Immich Docker path:

```bash
docker compose -f compose.yaml -f compose.immich-network.yaml down
docker compose -f compose.yaml -f compose.immich-network.yaml up -d --build
```

### Direct Binary

Native Linux runs can stay in the foreground or use a service manager:

```bash
mkdir -p .local
./timich-agent init -config .local/agent.json
./timich-agent serve -config .local/agent.json
```

The direct binary defaults to `.local/agent.json` when no config path is passed.
You can also set `TIMICH_AGENT_CONFIG_PATH`, `TIMICH_AGENT_DATA_DIR`, and
`TIMICH_AGENT_UPDATE_MANIFEST_URL` before starting the process. Semantic-enabled
release binaries also default to the `semantic-models.json` registry on their
own release tag for one-click semantic search setup; set
`TIMICH_AGENT_SEMANTIC_MODEL_MANIFEST_URL` only when you need to test or mirror
a different registry. Developers who need Debug-build Universal Links can set
`TIMICH_AGENT_APP_LINK_BASE_URL` to `https://link.dev.timich.runo.jp`.

For local filesystem media processing, direct native runs use the bundle-local
`timich-media-helper` executable when the release archive includes one for your
platform. Set `TIMICH_AGENT_MEDIA_HELPER_PATH` only when the helper is not next
to `timich-agent` or on `PATH`. Local image thumbnails and MP4/MOV poster
thumbnails require the media helper; the Go Agent does not silently fall back to
direct libvips, ffmpeg, or the built-in Go image renderer for those local media
operations.

The media helper uses backend tools such as bundle-local
`media-runtime/libvips/bin/vips` and `media-runtime/ffmpeg/bin/ffmpeg` when
present. If the bundle does not include them, install host `vips`/`ffmpeg`
executables and set `TIMICH_AGENT_VIPS_PATH` or `TIMICH_AGENT_FFMPEG_PATH` only
when they are not on `PATH`. When `TIMICH_AGENT_FFMPEG_PATH` is set, the helper
also discovers `ffprobe` in the same directory. HEIC/HEIF thumbnail generation
needs libvips with HEIF support. Without libvips, local image thumbnails remain
pending or failed until the helper can use an image backend. Without ffmpeg,
local videos remain registered but poster thumbnails are skipped until the
helper can use an ffmpeg backend. The Admin UI and `/status` response run a
short ffmpeg preflight against a generated JPEG fixture and show the detected version, common video
decoders, poster-smoke status, and last error when the helper is present but not
usable.

## Existing semantic indexes after an update

When an indexed library already has a published `.tidx` file, the Agent reads
its FP32 vectors in a shared heavyweight search-index worker and writes a sibling
`.tidx.sq8` file. The worker starts each index during a quiet period and
continues building it while the gallery, search and media endpoints serve
requests. Setting `heavyTaskWorkers` to zero pauses new assignments. Agent
shutdown cancels an ongoing conversion. A completed file is verified on
first use and remains usable after a restart with workers paused.
During conversion, searches read the original FP32 vectors sequentially. Pages
use the same relevance order before and after the derived file becomes ready.
For a media or date filter, the Agent delays near-duplicates among the first
80 matching candidates. This can change where a burst photo appears compared
with earlier Agent versions. A completed file is bound to the original index
checksum and published atomically. A restart resumes
conversion by rebuilding an unfinished file. The first search that detects a
missing or invalid derived file queues its repair, even when the last background
worker is going idle. After a temporary conversion failure, the scheduler wakes
for a retry in one minute when workers are enabled. Newly published generations use the same conversion
process. When publication overlaps a date or media filter, the search can still
resolve matching asset IDs from the index it already opened.

For about 349,000 vectors of dimension 768, allow about 265 MiB of additional
disk space per published index plus space for an in-progress replacement.
The original model, FP32 index and image embeddings are reused. Search reads
nearby FP32 candidates directly. Up to 4,096 known matches can use an
already warm compact cache or read selected blocks without loading the entire
index first. Its gallery snapshots use a
bounded read-only pool that releases connections when the search ends. Search can
temporarily share one compact index in memory and releases the reference after
two minutes of inactivity. With multiple source indexes, the first cached index
stays available across pages and the other indexes stream from disk. Operators can confirm conversion in the Agent log
with `compact semantic index ready` and identify searches using `compact SQ8`.

## Updating the Agent

Release bundles publish an immutable, tag-qualified
`agent-update-manifest.json` asset next to the downloadable archives and
checksums. Stable builds fetch the manifest through GitHub's moving
`releases/latest` alias. Prerelease builds select the newest published
prerelease through the GitHub Releases API, verify the manifest asset's declared
size and SHA-256 digest, and then read it. Every archive URL inside the manifest
remains fixed to its release tag. Published binaries and manifests also carry
that exact tag, so a later release candidate built from the same source commit
is still detected as an update. The Admin UI uses the authenticated
`/v1/update-check` endpoint to show whether a newer release is available in the
build's channel.

Base release bundles intentionally leave the default semantic registry URL
unset unless a complete, validated semantic model/runtime artifact set is
published with that release. Semantic-enabled releases include a
`semantic-models.json` registry, and the Admin UI can download the recommended
model pack and platform runtime pack from that registry when semantic search is
enabled.

Existing ONNX installations use the server from the installed platform runtime
pack. To enable on-demand model loading and release idle sessions after two
minutes, open **Semantic Models** in Admin and choose **Install runtime pack**
when the registry offers the updated version for your platform. The existing
model and embeddings are reused. Until the updated pack is available, the
installed pack can continue serving searches. Installations that explicitly set
`TIMICH_AGENT_SEMANTIC_ONNX_SERVER_PATH` should point it to the updated server
and restart the Agent.

### Reconciliation and Indexed Immich Sync

**Reconciliation** compares the datasource's current media list with the Agent
catalog, adding or updating entries and excluding media no longer in that list.
It has the same meaning for Local and indexed Immich datasources. In Admin's
**Datasource Tasks**, choose **Run reconciliation now** to reconcile all indexed
datasources. Passthrough Immich does not maintain a catalog and is not included.

Indexed Immich runs ordinary incremental sync every **30 minutes** and daily
reconciliation at **02:00** in the Agent's configured timezone by default. Local
reconciliation defaults to **04:00**, spreading out the scheduled full scans.
Explicit Immich `indexing.phase0SyncInterval` and `indexing.dailyFullSweepWindow`
settings are preserved; an omitted or empty daily clock now uses `02:00`.
Full reconciliation has the normal full-library network and database cost.

Startup and ordinary sync check whether the most recent scheduled reconciliation
has completed. An overdue run is caught up, including after an upgrade or downtime;
a failed run remains due and is retried at the next synchronization. A successful
manual reconciliation after that day's scheduled time also satisfies that run,
so a restart does not repeat it. Routine intervals otherwise remain incremental.

If datasource status asks for a full reconciliation after an upgrade, run one
full sync for that Immich Indexed datasource at a convenient time. Existing
gallery data remains available; incremental sync resumes after the reconciliation
completes. The migration preserves catalog identities. The daily reconciliation
or its overdue catch-up can also complete this full scan.

Incremental sync includes trash changes in its update window. After upgrading
from a version that missed trash transitions, one full sync removes stale entries
older than the current checkpoint.

Immich API keys cannot search locked assets: that requires an elevated login
session. Moving a photo to a locked folder, permanently deleting it, or revoking
access can therefore leave its indexed entry and cached thumbnail visible until
the next successful reconciliation, normally within about a day. Use **Run
reconciliation now** when you need these changes reflected sooner. Failed or
offline runs can extend that delay. A retained independent copy in another
datasource remains visible.

To target only that datasource, send an authenticated
`POST /v1/datasources/indexing/run` request with
`{"sourceKey":"YOUR_SOURCE_KEY","mode":"full"}`. Keep the existing data directory.

Indexed sync uses Immich's server time. If the datasource URL uses a reverse
proxy, preserve the upstream HTTP `Date` header and disable caching for
`/api/server/ping`; synchronize the Immich server and database clocks. An invalid,
cached, or backward clock response leaves the previous sync checkpoint intact.
Each sync adds one small clock request. Extremely dense capture timestamps can
exceed the metadata API's 1000-row paging boundary; in that case sync reports an
incomplete result and keeps the previous catalog and checkpoint. A full retry
does not remove this API limitation.

### Pre-Release Catalog Migration

This build uses unreleased catalog schema V5. Fresh installations need no
migration. A V4 catalog requires an explicit offline migration: normal startup
refuses it without resetting or automatically upgrading its data. Do not delete
the catalog to resolve this error.

The versioned `timich-agent pre-release-migrate-catalog-v4-v5` command reads an
existing V4 database and creates a **separate V5 output file**. It never switches
the running database or overwrites an existing output. V5 clusters Mixed/Local
Gallery rows by capture time and canonical ID, retaining a narrow position-seek
index; source selection, API ordering,
thumbnails, embeddings and published semantic indexes are retained. The command
copies committed SQLite WAL contents, verifies every Gallery field (including
NULLs), rebuilds day counts, and runs integrity and foreign-key checks. A file
whose version or Gallery layout is unexpected is refused.

Before a cutover, stop the Agent and all other database writers, including
automatic restarts. Retain a consistent backup of the complete state and
configuration, including Admin state and external semantic payloads, plus the
previous bundle/image. Allow space for a complete database copy, temporary
Gallery tables and a rollback journal in addition to the backups. Use a private
directory on the data volume, not a small RAM-backed temporary filesystem.

For a Docker Compose bundle, keep the same override file list, stop the old
Agent, and build the new image without starting the service:

```bash
compose_args=(-f compose.yaml)
if [ -f compose.immich-network.yaml ]; then
  compose_args+=(-f compose.immich-network.yaml)
fi
if [ -f compose.local-media.yaml ]; then
  compose_args+=(-f compose.local-media.yaml)
fi
docker compose "${compose_args[@]}" down

# Extract the new complete bundle before continuing.
docker compose "${compose_args[@]}" build timich-agent
docker compose "${compose_args[@]}" run --rm --no-deps \
  --entrypoint /usr/local/bin/timich-agent timich-agent \
  pre-release-migrate-catalog-v4-v5 \
  --source /var/lib/timich-agent/state/catalog-state-v1/catalog.db \
  --output /var/lib/timich-agent/state/catalog-state-v1/catalog-v5.db \
  --confirm-agent-stopped
```

For a stopped native service, use the exact catalog location under the
configured data directory:

```bash
./timich-agent pre-release-migrate-catalog-v4-v5 \
  --source /var/lib/timich-agent/state/catalog-state-v1/catalog.db \
  --output /var/lib/timich-agent/state/catalog-state-v1/catalog-v5.db \
  --confirm-agent-stopped
```

Success reports `fromVersion: 4`, `toVersion: 5`, `galleryRows`, `outputPath`,
and the exact Agent version/commit. The output is a standalone database with no
required WAL/SHM sidecars. While writers remain stopped, validate representative
pages and retain the V4 backup before manually installing the output at the
configured catalog path. Checkpoint and close all old database connections
before switching; never apply old `-wal`/`-shm` files to the new database. Do not
start the new Agent before this manual switch. Then verify Gallery, Tasks,
source fallback and semantic search before restoring background work.

The tool does not migrate Admin state or relocate external payloads; keep them
in place. It does not run discovery, rehash media, regenerate embeddings or
`VACUUM` the entire database. Unused pages remain available for reuse, so the
migrated file need not immediately shrink. Cancellation observed before
publication, or validation failure, does not publish an output. After a forced process kill, a private
`.timich-gallery-v5-*` staging directory may remain beside the requested output;
inspect that exact directory before removing it. A reported publication/sync
error may leave the output present: preserve and inspect it rather than retrying
over it. Roll back before new writes by restoring the matching old database and
bundle; after new writes, a rollback needs a separate data-preservation decision.

V4-to-V5 is the only offline catalog migration in this build. Older prerelease
schemas are not supported; keep their backups rather than treating them as V4.
Normal startup accepts only V5 or a fresh database and never runs migration.
Current-format recovery remains enabled: if membership for a valid published
semantic index is missing, V5 startup restores that derived mapping from the
index file without regenerating embeddings.

### Regular Updates After Migration

For Docker Compose installs, use the same compose file list you used before.
Build that list once, including only the overrides used by this installation:

```bash
# From the existing installation directory.
compose_args=(-f compose.yaml)
if [ -f compose.immich-network.yaml ]; then
  compose_args+=(-f compose.immich-network.yaml)
fi
if [ -f compose.local-media.yaml ]; then
  compose_args+=(-f compose.local-media.yaml)
fi
docker compose "${compose_args[@]}" down

# Download the new archive, then extract it over the existing bundle files.
# Keep .env, compose.immich-network.yaml, compose.local-media.yaml (when used),
# and .local.
# .local contains settings, the admin token, and paired devices.
tar -xzf ../timich-agent_NEWVERSION_linux_ARCH.tar.gz --strip-components=1

docker compose "${compose_args[@]}" up -d --build
docker compose "${compose_args[@]}" logs -f
```

After the service is back online, open the Admin UI and confirm the displayed
version.

For systemd or another native supervisor, treat the archive as one
versioned unit. The Native quick start creates configuration and
state under the bundle-relative `.local` directory. Before switching to another
versioned directory for the first time, stop the service and copy that complete
directory to a stable private location outside every bundle:

```bash
# Run from the old, stopped bundle directory. Choose a host-appropriate path.
state_root=/var/lib/timich-agent
install -d -m 0700 "$state_root"
cp -a .local/. "$state_root/"

# Configure the supervisor with these absolute paths before changing bundles:
# timich-agent serve \
#   -config /var/lib/timich-agent/agent.json \
#   -data-dir /var/lib/timich-agent/state
```

The equivalent environment variables are `TIMICH_AGENT_CONFIG_PATH` and
`TIMICH_AGENT_DATA_DIR`. Keep the original `.local` copy until the updated
service is verified; do not point the old and new service processes at the
shared state simultaneously.

After configuration and state use stable absolute paths, extract the complete
new bundle into a new directory. Atomically repoint the service working
directory or a `current` symlink to the new bundle, then restart and verify
`timich-agent version-json`, `timich-semantic-helper version`,
`timich-media-helper health --json`, and the Admin runtime status. Do not replace
only `timich-agent`: the media helper, semantic helper, semantic runtime, and
platform media runtimes are a coordinated release set. Keep the previous bundle
directory until the new service passes those checks so rollback does not mix
versions.

## Admin UI and APIs

The admin surface serves a small web management UI at
`http://AGENT_LAN_HOST:8081/`. The admin API requires the admin bearer token for
every route except `/healthz`, `/readyz`, `/version`, and the first-run
admin-token setup route.

The Admin UI groups setup and operations into Overview, Datasources, Tasks,
Search, Devices, and System tabs. It currently covers:

- agent status and remote browsing readiness
- first-run admin-token setup
- agent update checks
- datasource listing and adding Immich passthrough, Immich indexed, or
  configured local filesystem datasources
- datasource checks: Immich reachability and local filesystem configuration
- datasource catalog status for Immich and local filesystem datasources
- datasource task progress by phase, including media discovery, metadata,
  thumbnail, embedding, and search-index work; normal UI polling reads the last
  task snapshot immediately. `?refresh=1` also reads the latest snapshot; Admin
  requests never start a catalog-wide recount. Task snapshots are
  display-oriented: process-local activity and the scheduler's cached progress
  are overlaid on the last durable values, and running state is not restored
  from persisted snapshots after an agent restart. Until completion totals are
  available, the Tasks view omits `done` instead of presenting an unknown count
  as zero. Quick discovery, mirror sync, and semantic progress updates preserve
  the counts owned by unrelated task phases. An infrequent repair recount runs
  after background queues drain, or while heavyweight workers are explicitly
  paused because their queues cannot drain, and is canceled when Gallery or
  search activity arrives. Indexed-only Agents without local or semantic
  background work can repair the snapshot without a scheduler cache. Successful
  scheduled Immich syncs update the same snapshot immediately instead of waiting
  for that recount, and block repair admission while their ingestion work is
  active.
- manual reconciliation, plus failed metadata and thumbnail requeue for
  local filesystem datasources. Media discovery is single-flight; the UI disables
  the action while a run is active. Requeue actions move failed work back to the
  repair-priority queue without processing it in the request, so they also work
  while heavyweight workers are paused. When the Agent restarts, metadata or
  thumbnail jobs left `running` by the previous process are returned to their
  queues before background scheduling begins. Changing the heavyweight worker
  count affects only newly admitted bounded assignments: work that is already
  running completes normally under the worker budget it started with. Admin
  keeps every in-flight metadata, thumbnail, content-verification, embedding,
  or search-index phase displayed as `running`; only queued work with no active assignment is
  displayed as `paused` when the configured count is zero.
- background worker budget tuning for metadata, thumbnails, video previews,
  content verification, and semantic embeddings
- semantic model listing with installed, active, recommended, indexing, and
  deprecated state tags plus model install, activate, and uninstall actions
- Nearby Link Code approval
- pairing-code creation
- paired-device listing and revoke
- configured upload root status
- per-device upload policy editing and date-range upload-state reset
- remote browsing checks
- agent restart

Local filesystem maintenance includes metadata repair and three complementary scans.

Local images and videos use embedded capture dates when available, then the
primary file's modification time, then scan time. Dates without an embedded
timezone use the Agent `timezone` setting (the process/container timezone when
unset). Filenames are not used to infer dates.

After upgrading the Agent and media helper, use **Tasks → Metadata → Repair
metadata** to check capture dates for existing media. This also repairs failed
metadata and missing video durations. Date-only refresh preserves asset IDs,
thumbnails and embeddings and avoids re-hashing unchanged files. Enable at least
one heavyweight worker to process the queue. Successful checks are remembered,
including files without a capture date, so repeating repair skips completed
checks. Interrupted work resumes after restart; do not delete the catalog or
repair thumbnails to update dates.

The scans are:

- **Quick discovery** runs every five minutes by default. It traverses the
  directory tree but inspects files only in new directories or directories
  whose mtime changed, keeping routine NAS load low.
- **Reconciliation** runs once daily at `04:00` in the configured Agent
  timezone, and can also be started from Admin. It inspects every supported
  path and is the correctness boundary for additions, changes, moves, and
  removals that quick discovery can miss. Startup performs reconciliation only
  when the current daily occurrence has not completed.
- **Content verification** is offered once daily at its configured clock and
  re-hashes active file locations whose successful verification is oldest. It
  starts only when a heavyweight worker is idle at that time; otherwise that
  day's occurrence is recorded as skipped instead of accumulating queued work.
  Once admitted, it does not start another file while newly discovered metadata
  is settling, and it verifies one physical location per scheduler slice before
  yielding so runnable metadata, thumbnail, or semantic work can run first.
  Slices rotate fairly across Local datasources. Metadata, thumbnail, and
  content-verification system errors are retried after short phase-specific
  delays instead of being submitted in a tight loop; other healthy phases can
  continue during that delay.
  The per-datasource window lasts 30 minutes by default, including restarts,
  which spreads full-library verification across days instead of creating a
  large NAS load spike. Reaching the end of the window prevents the next file
  from starting but allows the file already being read to finish cleanly. A
  later daily occurrence never replaces a window that is still running; the
  schedule is reconsidered when that window finishes, without resetting its
  recorded progress. Initial metadata registration also records a successful
  content verification; ordinary reconciliation does not refresh that
  timestamp. Explicitly accepting a changed Local root ends any verification
  window for the previous root and records that occurrence as skipped.
  Set `contentVerificationDuration` to `"0"` to disable this task.

Configure the quick interval, daily reconciliation clock, content-verification
clock and duration, and two-minute file settling window under the datasource `scan`
settings. If a supported file cannot be statted during quick discovery, its
current catalog visibility is preserved and its parent directory is retried by
the next quick discovery.

New or changed files found by directory scans remain `settling` until their
size/mtime signature stays unchanged for the configured window. Metadata and
thumbnail workers return a source to settling when it changes during
processing, and metadata registration rechecks the latest Location deadline
before publishing. Verified Agent uploads are queued directly for metadata
immediately after atomic commit and do not wait for settling or an upload-idle
scan.
The Admin Tasks view reports quick discovery, reconciliation, and content
verification separately. Scheduling timestamps are stored with each root;
discovery diagnostics retain the most recent 64 runs per root and discovery
mode.

Existing datasources are shown read-only in the Admin UI. Editing and deletion
are intentionally deferred; add a new Immich datasource or select an existing
configured local media root when adding a local filesystem datasource. Static
demo datasources are configured through the JSON config file instead of the
current web form. When `Immich (Passthrough)` is configured, the add form is
disabled until that datasource is changed to `immich_indexed` through the
config file or primary datasource API.

The restart action gracefully stops the running process. It is useful when the
agent is supervised by Docker Compose, a NAS service, launchd, or systemd. When
running in the foreground, the process exits and must be started again manually.

If startup reports `recover local scan jobs during startup`, the Agent could not
return interrupted local metadata or thumbnail jobs to the queue. Startup stops
before workers and APIs start, so browsing through this Agent is unavailable
until the next successful start. Check the underlying database error in the
process logs and resolve its cause; do not delete the state directory to bypass
the error. A configured supervisor can restart the process. For foreground
execution, run the Agent again manually after resolving the cause. Database
recovery alone does not restart a stopped process. Confirm that local processing
resumes after startup, and stop the previous Agent before starting another
process against the same data directory.
