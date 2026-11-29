# Installation details

[Installation guide](../README.md) · [Documentation index](README.md)

## Native media dependencies

Use the complete Linux release bundle for your CPU. The Agent auto-detects
`timich-media-helper` and `timich-semantic-helper` beside its executable. Do not
mix helpers or runtimes from a different release or architecture.

For Local thumbnails, the media helper also needs `vips` (images) and
`ffmpeg`/`ffprobe` (video posters). It first uses bundle-local tools when present:

```text
media-runtime/libvips/bin/vips
media-runtime/ffmpeg/bin/ffmpeg
media-runtime/ffmpeg/bin/ffprobe
```

Otherwise install these tools using your Linux distribution's package manager.
For Debian/Ubuntu, use `sudo apt-get install libvips-tools ffmpeg`. For a NAS with
no supported host packages, Docker is the easier option: the release image
includes the media tools. HEIC/HEIF inputs need a libvips build with HEIF decoding
support; check the **Overview** runtime status with your own files.

If tools are installed outside `PATH`, set their paths before each Native start
or in your service-manager environment:

```bash
export TIMICH_AGENT_VIPS_PATH=/absolute/path/to/vips
export TIMICH_AGENT_FFMPEG_PATH=/absolute/path/to/ffmpeg
./timich-agent serve -config .local/agent.json
```

Keep `ffprobe` beside `ffmpeg`. Check `./timich-media-helper health --json` and
the Agent's Overview runtime status. Missing libvips leaves image thumbnails
pending/failed; missing ffmpeg leaves videos registered without poster
thumbnails. The Agent does not fall back to direct Go rendering when the media
helper is missing. An Immich passthrough library uses Immich's media instead.

The base Agent executable does not establish that an old NAS can run every
optional media or semantic runtime. If runtime health fails because of host
libraries, use a compatible Linux host or the matching Docker image; do not
substitute an amd64 runtime on ARM64.

## Load a published Docker image

The release also provides `timich-agent_VERSION_linux_ARCH.docker.tar.gz`, a
saved image for Docker, alongside the regular bundle. Use the regular bundle's
Compose files and a Docker image archive of the **same version and architecture**.
These are separate downloads; do not extract the image archive as a bundle.

Download the image archive and its matching `.sha256` file from the selected
release, verify with `sha256sum -c` on Linux or `shasum -a 256 -c` on Mac, then:

```bash
docker load -i timich-agent_VERSION_linux_ARCH.docker.tar.gz
```

The loaded image is tagged `timich-agent:VERSION`. In the extracted regular
bundle, use the README's Local Compose quick start, with these changes:

```bash
mkdir -p .local
docker compose -f compose.yaml -f compose.local-media.yaml run --rm --no-deps --pull never \
  --user "$(id -u):$(id -g)" timich-agent \
  init -config /var/lib/timich-agent/agent.json -data-dir /var/lib/timich-agent/state
```

Register `/media/photos` in `.local/agent.json` as shown in the README, then:

```bash
docker compose -f compose.yaml -f compose.local-media.yaml up -d --no-build
docker compose -f compose.yaml -f compose.local-media.yaml logs -f
```

This avoids rebuilding the image. The first optional semantic runtime/model
installation still needs downloads; loading an image alone does not make that
step offline. There is no need to build Agent source to use a release.

## Immich

An existing Immich library is an alternative to the Local quick start. Do not
add the Local mount or `localMediaRoots` unless you also want a local folder.

### Native Linux with Immich

After downloading and extracting the matching bundle, run:

```bash
./timich-agent init -config .local/agent.json
./timich-agent serve -config .local/agent.json
```

Open `http://127.0.0.1:8081/`, generate your admin token, and add the Immich
datasource as described below. Use an Immich URL reachable from this Linux
host, such as `http://192.168.1.10:2283`.

### Docker Compose with Immich

From the extracted bundle:

```bash
cp .env.example .env
```

If Immich runs in its own Compose project **on the same Docker engine**, join
its existing network:

```bash
cp compose.immich-network.example.yaml compose.immich-network.yaml
docker compose -f compose.yaml -f compose.immich-network.yaml up -d --build
docker compose -f compose.yaml -f compose.immich-network.yaml logs -f
```

The override expects `immich_default`. Change its external network name if
your Immich project uses another name. Then `http://immich_server:2283` is a
typical datasource URL. An external-network-not-found error means that this
network does not exist on the Docker engine running the Agent.

If Immich is on another machine or is not in a separate Compose network, omit
the Immich network override:

```bash
docker compose -f compose.yaml up -d --build
docker compose -f compose.yaml logs -f
```

Use its LAN URL from inside the container. `localhost` and `127.0.0.1` refer to
the Agent container, not the Docker host or another Immich container. On Docker
Desktop, `http://host.docker.internal:2283` can reach an Immich service running
on the Mac host. For an existing published image, load the same-version image
first and replace `--build` with `--no-build`.

### Add the Immich datasource

In Admin **Datasources → Add datasource**, enter the Immich URL and API key:

- **Immich (Passthrough):** uses Immich's gallery and search directly. Choose
  this for one Immich library; it must be the only datasource. No Timich
  semantic-model installation is needed.
- **Immich (Indexed):** copies metadata into the Agent's catalog and supports
  combining Immich with Local or other indexed libraries. Monitor discovery
  in Tasks; install a Timich semantic runtime/model if you want content search.

Then [pair your device](../README.md#add-your-library-and-pair-a-device) and
verify a photo opens. For existing passthrough installs that need to combine
libraries, see the [datasource configuration reference](configuration.md#datasource-kinds).

## Semantic search

Local and indexed Immich libraries can use a runtime and model installed from
Admin **Search → Semantic Models**. Use the default registry for your release;
the Agent selects the Linux amd64 or arm64 runtime for its own platform.
There is no requirement to install host Python or build a model for the normal
release installation. Browse the gallery first; semantic downloads and indexing
can take substantially longer than initial setup.

The model card, coverage and Tasks can currently show different counts. Inspect
Tasks and test a content query before concluding that an installed model has
failed. Explicit activation may not be offered by the UI in some releases;
UI-only completion of that step is not guaranteed. Operators who need to
investigate can use the [authenticated semantic APIs](api.md#admin-api).
Installing repeatedly is not a substitute for waiting for the same background
job to finish.

## Mac setup details

Use Docker Desktop's Linux engine, with arm64 on Apple Silicon or amd64 on
Intel. `docker info --format '{{.Architecture}}'` shows the engine architecture;
use that when Terminal is running under Rosetta. The Linux bundle is an input
to Docker, not a macOS executable.

Use a normal exported photo folder with read access. Docker Desktop must have
access to that folder in its file-sharing settings; macOS may separately ask
for access to Pictures or removable volumes. For an external drive, use its
mounted `/Volumes/DRIVE/...` path in `.env` and keep it mounted. Inside the Agent
container it is still `/media/photos`. Export originals from Apple Photos;
the `.photoslibrary` database and iCloud-only placeholders are not supported
datasources.

The iPhone connects to the **Mac's LAN address** and published Media port, not
the Linux VM/container address or `127.0.0.1`. Keep Docker Desktop running, allow
trusted-LAN connections in the Mac firewall, and prevent sleep while serving.
This guide does not claim a verified macOS Native installation; developers can
find source-build instructions in [Development](development.md).
