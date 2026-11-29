# timich-agent

Timich Agent lets paired apps, such as Timich for iOS, browse photos and videos
stored on your computer, NAS or home server. Start with **a local photo folder**
or **an existing Immich library**. Immich is not required for Local libraries.
Optional Timich Reach access lets you browse away from home without router port
forwarding. For a paired MCP client, see [timich-mcp](https://github.com/rsahara/timich-mcp).

## Choose your setup

| Where the Agent will run | CPU / release architecture | Installation |
| --- | --- | --- |
| Linux PC, Intel/AMD NAS or home server | `x86_64` → `amd64` | [Native](#native-linux) or [Docker Compose](#docker-compose-linux-and-mac) |
| 64-bit ARM Linux, ARM NAS or Raspberry Pi with a 64-bit OS | `aarch64` / `arm64` → `arm64` | [Native](#native-linux) or [Docker Compose](#docker-compose-linux-and-mac) |
| Mac with Apple Silicon | `arm64` | [Docker Desktop](#mac-users), using the Linux arm64 bundle |
| Intel Mac | `x86_64` → `amd64` | [Docker Desktop](#mac-users), using the Linux amd64 bundle |

Native runs directly on **Linux** and needs host media tools. Docker Compose
includes those tools in a Linux container and needs Docker Engine with Compose
v2 (Linux) or Docker Desktop (Mac). The setup and library features are the same
on amd64 and arm64; choose matching Agent, helper and runtime files throughout.
Semantic model processing speed depends on your CPU and available memory.

Check Linux architecture with `uname -m`. Use a 64-bit OS; 32-bit ARM is not a
release target. Current releases provide Linux amd64 and arm64 downloads, not a
macOS Native bundle. A Linux binary cannot run directly in macOS Terminal.

Choose your library independently of the installation method:

- **Local folder:** follow either quick start below, then [add your library](#add-your-library-and-pair-a-device).
- **Immich:** use the [Immich setup](docs/installation.md#immich), then pair your device.

## Download a release bundle

Open [Latest release](https://github.com/rsahara/timich-agent/releases/latest).
Use assets attached to that release, not GitHub's **Source code** downloads.
Set `agent_version` to its version without the leading `v`, and `agent_arch`
from the table above:

```bash
agent_version=VERSION
agent_arch=amd64  # Use arm64 for 64-bit ARM Linux or Apple Silicon.
agent_archive="timich-agent_${agent_version}_linux_${agent_arch}.tar.gz"
agent_release="https://github.com/rsahara/timich-agent/releases/download/v${agent_version}"
curl -fLO "$agent_release/$agent_archive"
curl -fLO "$agent_release/$agent_archive.sha256"
```

Verify the checksum before extracting. On Linux:

```bash
sha256sum -c "$agent_archive.sha256"
```

On Mac, use `shasum -a 256 -c "$agent_archive.sha256"` instead. Continue only if
verification reports **OK**:

```bash
mkdir -p timich-agent
tar -xzf "$agent_archive" -C timich-agent --strip-components=1
cd timich-agent
```

The same bundle contains the Native binaries and Docker Compose files. Keep its
files together. On Mac, skip Native commands and go to Docker Compose.

## Native (Linux)

This quick start uses a photo folder directly, with no Docker or Immich.

**1. Prepare media tools.** Local images need `libvips`; video poster thumbnails
need `ffmpeg` and `ffprobe`. Use bundled `media-runtime` tools when included.
Otherwise, for Debian/Ubuntu:

```bash
sudo apt-get update
sudo apt-get install libvips-tools ffmpeg
```

For other Linux/NAS systems and HEIC support, see
[native media dependencies](docs/installation.md#native-media-dependencies).
The Agent uses the bundled `timich-media-helper`; installing vips alone does
not replace that helper.

**2. Initialize before starting the Agent.** Run from the extracted bundle:

```bash
./timich-agent version
./timich-agent init -config .local/agent.json
```

`init` is for a fresh installation and refuses to overwrite an existing config.

**3. Register your photo folder.** Edit the generated `.local/agent.json` before
running `serve`. Add this top-level field, keeping the other generated settings
and valid JSON commas. Replace `/srv/photos` with an existing **absolute Linux
host path** that this user can read:

```json
"localMediaRoots": [
  { "key": "photos", "path": "/srv/photos" }
]
```

Leave `datasources` empty until you add the Local datasource in the UI. This
allowlist makes only the registered folder selectable. You do not need an
Immich URL or API key.

**4. Start and finish setup.**

```bash
./timich-agent serve -config .local/agent.json
```

Keep this terminal running. Open [Admin UI](http://127.0.0.1:8081/) on this
computer and continue with [library setup and pairing](#add-your-library-and-pair-a-device).
Ctrl-C stops a foreground run; run the same `serve` command to start again.
See [operations](docs/operations.md) for service-manager settings.

## Docker Compose (Linux and Mac)

Start Docker Engine or Docker Desktop first. These commands use a local photo
folder and **do not join an Immich network**. Run from the extracted bundle.

**1. Choose the host folder.**

```bash
cp .env.example .env
cp compose.local-media.example.yaml compose.local-media.yaml
mkdir -p .local
```

Edit `.env` to set these entries, replacing the existing Remote Browsing value.
Use your existing **absolute host path** (quote it if it contains spaces):

```dotenv
TIMICH_AGENT_LOCAL_MEDIA_HOST_PATH="/srv/photos"
TIMICH_AGENT_REMOTE_BROWSING_ENABLED=false
```

On Mac, use a folder such as `/Users/yourname/Pictures/TimichLibrary`; see
[Mac users](#mac-users) for Docker Desktop permissions. The Local mount is
read-only. Remote Browsing can be enabled later if you want it.

**2. Create the configuration before starting the service.** The one-off command
builds the image and initializes `.local/agent.json`; it exits without starting
the Agent's web servers. Run initialization as your user so the generated config
can be edited without root permissions:

```bash
docker compose -f compose.yaml -f compose.local-media.yaml run --rm --no-deps --build \
  --user "$(id -u):$(id -g)" timich-agent \
  init -config /var/lib/timich-agent/agent.json -data-dir /var/lib/timich-agent/state
```

Edit `.local/agent.json` and add the following top-level field, keeping the other
settings. Use the **container path**, even on Mac:

```json
"localMediaRoots": [
  { "key": "photos", "path": "/media/photos" }
]
```

The host path belongs in `.env`; `/media/photos` belongs in `localMediaRoots`.
You have now registered the root before the first service start, so no extra
stop/edit/restart cycle is needed.

**3. Start and finish setup.**

```bash
docker compose -f compose.yaml -f compose.local-media.yaml up -d --build
docker compose -f compose.yaml -f compose.local-media.yaml logs -f
```

Open [Admin UI](http://127.0.0.1:8081/) and continue below. Ctrl-C leaves `logs`
without stopping the service. To stop it:

```bash
docker compose -f compose.yaml -f compose.local-media.yaml down
```

Keep the same `-f` file list for subsequent commands and updates. The complete
configuration and state live in `.local` beside the bundle; keep that directory.
For slow/offline builds, see [loading the published Docker image](docs/installation.md#load-a-published-docker-image).

## Add your library and pair a device

1. In the Admin UI, use **Generate token** and save the admin token securely.
   If entering your own, use **16–128 ASCII letters and digits**.
2. For Local: open **Datasources → Add datasource**, choose **Local datasource**,
   give it a name and select root **photos**. Click **Add datasource**. For
   Immich, follow the [Immich setup](docs/installation.md#immich) instead.
3. Check **Tasks** for discovery, metadata and thumbnails. Use **Run
   reconciliation now** if you need to trigger discovery. Newly found files
   normally settle for two minutes before processing; large libraries take
   longer. Check **Overview** for media-helper errors if thumbnails do not progress.
4. In **Devices**, create a pairing code/link and choose a Media API URL your
   phone can reach, for example `http://192.168.1.20:8082`. Pair Timich on the
   same trusted LAN. `127.0.0.1` on the phone refers to the phone, not this Agent.
5. Confirm that Timich displays the gallery and opens a photo. Filename browsing
   does not require a semantic model. For optional content-based search, use
   **Search → Semantic Models** to install the recommended runtime and model,
   then check Tasks for embeddings and the search index. Use the model's
   activation control when offered. See
   [semantic setup troubleshooting](docs/installation.md#semantic-search).

Your computer/server must remain running for clients to access its library.
If a firewall asks, allow access only on your trusted LAN.

## Mac users

Install and start [Docker Desktop for Mac](https://docs.docker.com/desktop/setup/install/mac-install/),
then follow **Download a release bundle → Docker Compose → library setup**.
Apple Silicon uses Linux **arm64**; Intel Mac uses Linux **amd64**. Do not execute
`./timich-agent` from either Linux bundle on macOS, and do not force amd64
emulation on Apple Silicon.

Share your photo folder with Docker Desktop when prompted. If a folder under
Pictures or an external disk is denied, check Docker Desktop file sharing and
macOS privacy permissions. Use an ordinary folder of original image/video files;
an Apple Photos `.photoslibrary` package is not a supported library connector.
Export originals from Photos to a separate folder first, and ensure iCloud files
are downloaded. Allow LAN connections through the Mac firewall, keep Docker
Desktop running and prevent Mac sleep while serving the library.

## Remote access, updates and help

The Admin (`8081`) and Media (`8082`) APIs use plain HTTP on a **trusted LAN**.
Do not expose these ports to the internet or forward them on your router.
For host-only access, use the [listen/port settings](docs/operations.md#docker-compose).
Remote Browsing through Timich Reach is optional; enable it after local pairing
works and run the Admin UI checks. See [security details](docs/security.md).

Before updating, stop the Agent and back up `.local`, `.env` and your Compose
overrides. Replace the **complete bundle**, preserving those files. If startup
asks for a catalog migration, follow the [update and migration guide](docs/operations.md#updating-the-agent);
do not delete state to get past it.

For configuration, APIs, maintenance and source builds, use the
[documentation index](docs/README.md). Report bugs through
[GitHub issues](https://github.com/rsahara/timich-agent/issues) and security
problems using [SECURITY](https://github.com/rsahara/timich-agent/blob/main/SECURITY.md).
Licensed under the [MIT License](LICENSE).
