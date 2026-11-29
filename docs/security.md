# Communication and pairing security

[Installation guide](../README.md) · [Documentation index](README.md)

## Communication Security Notes

- The local admin and media APIs are plain HTTP by default. Treat them as
  trusted-LAN or host-local surfaces only. For Docker Compose, keep the
  in-container listen addresses at their defaults and restrict the published
  host ports to `127.0.0.1`. For direct binary runs, bind both
  `adminListenAddress` and `mediaListenAddress` to loopback addresses. Use the
  local browser or SSH tunnels as needed.
- Timich Reach does not require inbound access to your home network. The agent
  opens the remote-browsing control plane outbound using gRPC over HTTP/2 with
  publicly trusted TLS, then signs short-lived control-plane bearer tokens with
  the relay private key stored on the agent host.
- Client app requests still use Timich session authorization. Local LAN
  requests use access tokens scoped to the `timich-agent` media API, while
  remote-browsing requests are authorized through the Reach session path.
- Optional WebRTC media sessions are for supported clients and network paths.
  They use WebRTC's encrypted transport, but they do not replace pairing,
  session checks, or media-route authorization.
- Immich credentials stay on the agent host. Client apps and Timich Reach use
  Timich-issued sessions and relay credentials instead of receiving the Immich
  API key directly.

## Pairing Security Notes

- Nearby Link uses a short six-digit Link Code only for human confirmation on a
  trusted LAN. The app also receives a high-entropy poll token that is stored by
  the agent only as a salted hash. Admin approval requires the authenticated
  Admin API, and the approved app session is delivered only once to the polling
  app that holds the poll token. The same poll token is required when the app
  cancels its own pending Nearby Link request.
- Nearby Link requests are short-lived, limited in number, and separate from
  manual pairing sessions so creating or approving a Link Code does not replace
  the current manual pairing code.
- Pairing codes are one-time 128-bit random values encoded as 32 hex characters.
- The Admin API creates the manual pairing code first. The Admin UI or
  `/v1/pairing-links` can then generate a Timich app Universal Link and QR code
  from an operator-selected phone-reachable media API URL. Treat that link like
  the code itself until it expires because it contains the one-time code and
  media API URL. The agent will not silently embed `localhost`, `127.0.0.1`, or
  wildcard listen addresses in QR links; code creation still succeeds when no
  phone-reachable URL candidate is available.
- The agent keeps only one active pairing session at a time; creating a new code
  replaces any earlier unredeemed code.
- After five failed redemption attempts against the active pairing session, the
  agent invalidates that session and requires the operator to create a fresh
  pairing code.
- Access tokens are short-lived, device-scoped, and audience-scoped for the
  local `timich-agent` media API.
- Refresh tokens are stored at rest as salted hashes in the paired-device
  registry instead of being persisted verbatim.
- Refresh tokens rotate on use. If a response is lost, repeating the last
  refresh with its original secret request key returns the same replacement
  until it expires or rotates again. Treat the token and request key together
  as a bearer credential. The Agent persists only a hash of the pair. A
  previous refresh token by itself has a two-minute retry window.
  Device revocation ends both forms of retry immediately.
- Immich datasource API keys are stored in the local agent config file with
  owner-only file permissions. This is an accepted risk for the current
  Docker/package milestone because the agent does not yet have a separate local
  secret store. The admin UI and API only show whether a key is configured, not
  the key value.
- The session-signing key and relay private key remain plaintext in the local
  state file because the single-process agent must read them directly to mint
  app-session tokens and sign relay connection tokens, and does not yet have a
  separate local secret store.
- The relay private key is generated automatically by the agent. The agent
  registers only the matching public key with the Timich Reach server; users do
  not need to install client certificates or server-issued bootstrap secrets.
  Before first registration, unauthenticated LAN info does not expose the agent
  ID; setup and pairing still happen on a trusted LAN. The relay server
  rate-limits new first-write registrations by client address, and the agent
  retries registration if the server asks it to slow down.
- Config, identity state, and device-registry files are replaced with atomic
  temp-file writes so an interrupted write does not leave a truncated JSON file
  behind.
