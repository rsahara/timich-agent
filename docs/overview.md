# About Timich Agent

[Installation guide](../README.md) · [Documentation index](README.md)

## Why Timich Agent

Timich Agent grew from wanting a photo system that keeps the library at home,
makes the transition between local and remote browsing feel seamless, and can
run continuously on modest hardware such as a NAS. Remote access should not
require exposing the photo library directly or operating a server-class
machine at home.

NAS-friendly operation is a lasting design constraint, not a one-time release
target. Normal browsing and connection handling should remain lightweight and
predictable. Heavier optional work, such as thumbnail generation and semantic
indexing, should stay observable, configurable, and pausable so it does not
take over the host. Future Agent features are expected to preserve that
separation.

If you want MCP clients such as Codex to search and preview media through a
paired Agent, run [`timich-mcp`](https://github.com/rsahara/timich-mcp) on the
machine where the MCP client runs.

## Features

- Pair trusted devices with one-time codes, scoped access tokens, and refresh
  tokens, so client apps do not need direct access to your Immich credentials.
- Browse the library at home or away. On the trusted LAN, client apps talk to
  the agent directly; away from home, they can use a relay service such as
  Timich Reach while Immich stays behind your home network.
- Keep the remote-browsing path outbound-only with a gRPC control-plane stream
  from the agent to Timich Reach, so home routers do not need inbound
  port-forward rules.
- Keep browsing fast with separate asset search, preview, detail-preview, and
  original media paths. Clients can render a responsive gallery first, then
  fetch heavier media only when the user needs it.
- Use WebRTC media sessions for supported clients. When the network path allows
  it, a client can negotiate peer-to-peer media transfer with the machine
  running the agent, such as your NAS.
- Manage the operational pieces locally: agent identity, paired-device state,
  session signing, relay credentials, admin token, and Immich datasource config
  all live on the agent host.

At a high level, `timich-agent` sits between client apps and a home media
library:

```mermaid
flowchart LR
  subgraph LAN["Home network / trusted LAN"]
    LocalApp["Client app<br/>(e.g. Timich iOS)"]
    Agent["timich-agent<br/>NAS / mini PC / home server"]
    Library["Media library<br/>(e.g. Immich)"]

    LocalApp <-->|"Pairing, search,<br/>preview, original media"| Agent
    Agent <-->|"Datasource API<br/>and media fetches"| Library
  end

  subgraph Away["Away from home"]
    RemoteApp["Client app<br/>(e.g. Timich iOS)<br/>mobile network / remote Wi-Fi"]
    Relay["Relay service<br/>(e.g. Timich Reach)"]
  end

  RemoteApp <-->|"HTTPS remote browsing<br/>session + search/preview API"| Relay
  Relay <-->|"Outbound gRPC control plane<br/>over TLS; no router port-forward"| Agent
  RemoteApp <-.->|"Optional WebRTC media session<br/>encrypted transport; supported clients"| Agent
```
