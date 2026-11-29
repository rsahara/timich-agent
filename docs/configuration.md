# Configuration reference

[Installation guide](../README.md) · [Documentation index](README.md)

## Configuration Reference

A starter config created by `timich-agent init` looks like this:

```json
{
  "agentName": "your-hostname",
  "adminListenAddress": "0.0.0.0:8081",
  "mediaListenAddress": "0.0.0.0:8082",
  "dataDir": "state",
  "deviceLimit": 32,
  "appLinkBaseURL": "https://link.timich.runo.jp",
  "relayConnectionAddress": "https://control.timich.runo.jp:18090",
  "remoteBrowsing": {
    "enabled": false,
    "serverURL": "https://timich.runo.jp"
  },
  "mediaRuntime": {
    "helperPath": "",
    "vipsPath": "",
    "ffmpegPath": ""
  },
  "datasources": []
}
```

### Datasource kinds

The datasource `kind` selects both the connector and the catalog behavior:

| `kind` | Behavior | Allowed topology |
| --- | --- | --- |
| `immich` | Passthrough: gallery, filters, filename search, and semantic search are requested from Immich at query time. Timich still signs asset IDs and proxies media. | Exactly one datasource total. This is the default Immich choice in the Admin UI. |
| `immich_indexed` | Indexed: Immich metadata is synchronized into the Timich-owned catalog and can use Timich semantic indexing. | Can be combined with indexed Immich and local filesystem datasources. |
| `local_filesystem` | Indexed local filesystem library. | Can be combined with other indexed datasources. |

Use passthrough when Immich should remain the source of truth for gallery and
search while Timich Reach provides remote access. A minimal passthrough config
with an independent device-upload destination looks like this:

```json
{
  "datasources": [
    {
      "name": "Home Immich",
      "kind": "immich",
      "url": "http://immich_server:2283",
      "accessToken": "IMMICH_API_KEY"
    }
  ],
  "uploadRoots": [
    {
      "key": "camera-uploads",
      "path": "/mnt/timich-upload"
    }
  ]
}
```

`uploadRoots` and per-device upload policy are independent of datasource
catalog behavior, so uploads remain available with `kind: "immich"`. An upload
root does not count as a second datasource.

Use indexed kinds when combining Immich with a NAS or another library:

```json
{
  "localMediaRoots": [
    {
      "key": "nas-photos",
      "path": "/media/photos"
    }
  ],
  "datasources": [
    {
      "sourceKey": "89abcdef01234567",
      "name": "Home Immich",
      "kind": "immich_indexed",
      "url": "http://immich_server:2283",
      "accessToken": "IMMICH_API_KEY",
      "indexing": {
        "phase0SyncInterval": "30m",
        "dailyFullSweepWindow": "02:00"
      }
    },
    {
      "sourceKey": "0123456789abcdef",
      "name": "NAS Photos",
      "kind": "local_filesystem",
      "rootKey": "nas-photos",
      "scan": {
        "immichExternalLibraryMappings": [
          {
            "sourceKey": "89abcdef01234567",
            "originalPathPrefix": "/mnt/photos"
          }
        ],
        "quickScanInterval": "5m",
        "reconciliationTime": "04:00",
        "contentVerificationTime": "04:00",
        "contentVerificationDuration": "30m",
        "settlingDuration": "2m"
      }
    }
  ]
}
```

When the Immich Indexed datasource is an Immich external library backed by the
same files as the Local datasource, declare their relationship with
`immichExternalLibraryMappings`. `originalPathPrefix` is the external-library
prefix returned by Immich, while the Local root represents that prefix; for
example, Immich `/mnt/photos/2026/family.jpg` corresponds to Local relative path
`2026/family.jpg`. The referenced `sourceKey` must name an `immich_indexed`
datasource, and prefixes for the same Immich datasource must not overlap.

This explicit mapping is required because Immich external-library checksums can
identify the source path instead of the file contents. Timich computes the
Local file's content SHA-1 and size and uses that exact identity for both source
rows. It does not guess from filenames, dates, or visual similarity. Without a
mapping, the two datasource rows remain separate even when their paths appear
related.

The optional `indexing` object is valid only for `immich_indexed`. If an
`immich` passthrough datasource appears with any other datasource, config load
fails before the Agent starts with an actionable error. Admin API mutations
return HTTP `409` with
`immich_passthrough_requires_single_datasource` for the same conflict.

Optional device-upload storage settings can be added when device uploads are
enabled:

```json
{
  "timezone": "Asia/Tokyo",
  "uploadRoots": [
    {
      "key": "nas-photos",
      "path": "/mnt/timich-upload",
      "tempPath": "working/.timich-upload-tmp"
    }
  ]
}
```

`timezone` uses an IANA timezone name and controls agent-local dates such as
future upload path date tokens. `uploadRoots[].path` is the path inside the
agent runtime or container; mount the matching host/NAS directory with Docker
Compose before selecting that root for a device. `uploadRoots[].tempPath` is
optional, relative to the upload root, and defaults to `.timich-upload-tmp`.
Use a nested value such as `working/.timich-upload-tmp` when temporary part
files should live under an explicit working directory inside the same root.

On Unix, each upload root can optionally set account names for uploaded files
and their parent directories:

```json
{
  "key": "camera-uploads",
  "path": "/media/uploads",
  "tempPath": ".timich-upload-tmp",
  "ownerUser": "photo-user",
  "ownerGroup": "media-group"
}
```

Names are resolved inside the Agent runtime, independently for each field.
Omitting a field preserves the operating system's default for that ownership
component; omitting both preserves existing behavior. Account lookups are cached
for the running process, so restart after changing account mappings. The Agent
must have permission to assign the requested UID/GID. Unknown accounts,
unsupported platforms, or failed ownership, read/write, or timestamp probes block that
upload root and report a reason; the Agent does not silently upload with
another owner.

If the upload filesystem cannot represent a supplied capture timestamp, the
Agent keeps the file's upload modification time and logs
`capture_mtime_unrepresentable` with the upload ID. The upload still completes
and the original capture timestamp stays in the upload record.

The Agent assigns ownership before writing media bytes to the temporary file
and checks it again before finalization. The final hard link preserves that
ownership. Newly created temporary subdirectories and final parent directories
receive the configured ownership. Existing directories keep their ownership
and permissions, including parents reused by an upload. This avoids changing
who can access, delete, or rename their existing contents. The root directory
itself, Agent private state, and other existing media are not recursively
changed. Existing uploaded files require a separate migration if their
ownership needs correction. File and directory modes continue to follow the
process umask and filesystem ACLs.

When either ownership field is configured, prepare file and directory access
on the host/NAS through ownership, group permissions, or ACLs:

- The Agent needs read (list) and search (execute) access to the upload root
  and every directory it traverses inside that root. It also needs write
  access to the root, temporary directory, final destination, and any parent
  where it creates subdirectories. These permissions must remain available
  after ownership assignment. Ancestors outside the upload root need search
  access only. Writable but unreadable directories are not supported with
  ownership configured.
- The Agent also needs read and write access to uploaded files after ownership
  assignment: writing receives chunks, and reading verifies the completion
  checksum. Write-only access cannot complete an upload.
- The Agent must also be able to set the temporary file's modification time
  after ownership assignment. On Linux, setting a specific timestamp on a
  file owned by another UID requires `CAP_FOWNER`.
- The intended user needs write and search access to the final parent, plus
  search access through its ancestors, to delete, rename, or save by replacing
  uploaded files. With a `{filename}` path pattern, that parent is the upload
  root itself. File ownership alone does not grant these directory permissions.

Existing directories are operator-managed. A different directory owner is
allowed when the required access is in place; the Agent does not automatically
repair existing directory ownership or permissions.

An upload root's `ready` status means the Agent can create and remove its own
file in the root, then create a temporary file, assign the configured ownership,
reopen it for reading and writing, set its modification time, and remove it.
Ownership checks run in the
temporary directory, where uploaded media is created, using the same creation
mode, umask, and inherited ACLs. This allows a root with the sticky bit set when
uploads can be linked into it. A temporary directory that prevents removal of
files after ownership assignment is blocked before starting an upload.

If a temporary probe cannot be removed because of its assigned ownership, the
Agent attempts to reclaim and remove that probe while still reporting the
failed deletion check. These checks do not verify access to every final parent
or guarantee the intended user's permissions to delete, rename, or replace
files. An inaccessible final parent can cause finalization to fail even when
the root reports `ready`.

For Docker, host account names must be visible inside the container. On hosts
whose `/etc/passwd` and `/etc/group` contain only account metadata (password
hashes belong in `/etc/shadow`), read-only account-file mounts can provide the
host name-to-ID mappings:

```yaml
services:
  timich-agent:
    volumes:
      - /etc/passwd:/etc/passwd:ro
      - /etc/group:/etc/group:ro
```

Use the account names from those files in `ownerUser` and `ownerGroup`; keep
password databases such as `/etc/shadow` outside the container.

The Agent keeps uploaded-asset ledger rows so media is not re-uploaded after
destination files are deleted, but it runs daily maintenance to prune old upload
sessions, audit rows, stale temporary files, and the SQLite WAL.

At startup, the Agent creates `tmp` under `dataDir` and uses it for SQLite and
process temporary files when `SQLITE_TMPDIR` or `TMPDIR` are not already set.
This avoids filling small NAS `/tmp` tmpfs mounts during large catalog or
semantic-index operations.

`mediaRuntime.helperPath`, `mediaRuntime.vipsPath`, and
`mediaRuntime.ffmpegPath` are optional. Leave them empty for Docker Compose
bundles because the image includes `timich-media-helper` and installs media
backend tools on `PATH`. Native bundles auto-detect `timich-media-helper`,
`media-runtime/libvips/bin/vips`, and `media-runtime/ffmpeg/bin/ffmpeg` when
present. Set absolute paths only when you want to override the bundled/PATH
helpers.

For direct binary runs, set `adminListenAddress` to `127.0.0.1:8081` if you
want to opt out of LAN admin access and use only the local browser,
authenticated admin API, or SSH tunnel workflows. Set `mediaListenAddress` to
`127.0.0.1:8082` as well if the media API should also stay host-local; LAN
client apps need it to remain reachable on the trusted network. For Docker
Compose, restrict the host-side port publishing instead of changing these
in-container listen addresses to loopback.

QR/link pairing is generated per pairing code from the Admin UI or Admin API.
Choose or enter the Media API URL that the app device can reach on the trusted
LAN. Manual pairing-code creation does not depend on a selected URL.

An `immich_indexed` datasource is synchronized into the Agent-owned SQLite
catalog and participates in the same gallery, filename, filter, and semantic
search path as local filesystem datasources. Indexed search does not call Immich
search APIs at request time. An `immich` datasource instead relays supported
search requests directly to Immich and does not populate or schedule the local
catalog. Both kinds use Immich for `preview`, `detail_preview`, and `original`
bytes through the Agent media proxy. On the first start after adding or
upgrading an indexed Immich datasource, gallery/search results can be empty or
partial until its initial full sync completes. A `static_demo` datasource can
also serve a generated sample bundle from local disk for repeatable local
testing.
