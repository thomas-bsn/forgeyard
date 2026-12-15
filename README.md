# Forgeyard

**A self-hosted PaaS that deploys Docker containers across your own machines from a web UI.**

[![CI](https://img.shields.io/github/actions/workflow/status/thomas-bsn/forgeyard/ci.yml?branch=main&style=flat&label=CI)](.github/workflows/ci.yml)
[![Go](https://img.shields.io/badge/go-1.27-00ADD8?style=flat)](go.mod)
[![Image](https://img.shields.io/badge/ghcr.io-forgeyard-2496ED?style=flat)](https://github.com/thomas-bsn/forgeyard/pkgs/container/forgeyard)

Running a few apps for friends or a small team usually means editing compose files over SSH, creating DNS records by hand and wiring a reverse proxy for every new service. Forgeyard turns that into a form: pick an image, a Dockerfile or a docker-compose file, and the app gets its own subdomain, DNS record and HTTPS certificate.

It is built for home servers and small VPS fleets. One server holds the UI, the API and the database; each machine that runs apps hosts a small agent that always dials out to the server, so a node behind a home router needs no open port. Users never pick a machine: admins add nodes, and Forgeyard places apps on them.

[![Creating an app: it gets its subdomain, then live logs](.github/assets/demo.gif)](.github/assets/demo.gif)

*Recorded on a demo instance with synthetic data.*

## Features

- **Deploy from an image, a Dockerfile or a compose file** — each compose service becomes an app with its own network, `depends_on` ordering, jobs and per-service redeploys.
- **Automatic DNS and HTTPS** — records are created at Cloudflare, OVH, Gandi or Porkbun; Traefik on each node routes and terminates TLS, alone or behind an existing reverse proxy.
- **Multi-node** — agents join with a one-time token over mutual TLS, report metrics, and can be reached through a tunnel when the node has no public IP.
- **Zero-downtime redeploys** — the new container starts next to the old one and takes the traffic only once it is healthy.
- **Operations from the browser** — live logs, a web terminal, an SSH/SFTP gateway on port 2222, per-app metrics and event log, NVIDIA GPU passthrough, S3 backups with restic and `pg_dump`.
- **Accounts and community** — Discord SSO or password login, account requests with admin approval, public profiles, a support tab with Discord notifications.

| | |
|---|---|
| ![Nodes page with two machines](.github/assets/nodes.png) | ![Network map: entry, nodes, Docker networks and containers](.github/assets/network.png) |
| Nodes and their load | Network map, from the entry point to each container |
| ![App page with CPU and memory over the last hour](.github/assets/app.png) | ![Web terminal inside a container](.github/assets/terminal.gif) |
| Per-app observability | Web terminal in a container |
| ![Creating a docker-compose project](.github/assets/project.gif) | ![Adding a node: the checks turn green](.github/assets/add-node.gif) |
| A compose project started in dependency order | Adding a node, with each step checked |

## Architecture

```mermaid
flowchart LR
    Browser -->|HTTPS :8080| Server
    Server --- SQLite[(SQLite)]
    Server -->|API| DNS[DNS provider]
    Server -->|webhook / bot| Discord
    AgentL[Agent: local node] -->|gRPC stream, mTLS :8081| Server
    AgentR[Agent: remote node] -->|gRPC stream, mTLS :8081| Server
    AgentL -->|Docker socket| DockerL[Docker + Traefik + apps]
    AgentR -->|Docker socket| DockerR[Docker + Traefik + apps]
    Visitor -->|app.domain| DockerL
    Visitor -->|app.domain| DockerR
```

- **Two binaries, one codebase.** `cmd/server` serves the React UI (embedded in the binary), the JSON API and the agent port; it never talks to Docker. `cmd/agent` is the only component that touches a Docker socket.
- **Desired state, not commands.** The server sends each node the full list of its apps; the agent converges Docker toward it on every change and every 30 seconds.
- **Outbound-only agents.** The agent opens the single bidirectional gRPC stream; logs, terminals and HTTP tunnels are multiplexed over it.
- **Host access is opt-in.** Bind mounts are forbidden unless a superadmin approves exact paths, modes and node ([ADR 0001](docs/adr/0001-bind-mount-approval-scope.md)).

## Tech stack

| Layer | Technologies |
|---|---|
| Server | Go 1.27, `net/http`, coder/websocket, `x/crypto/ssh`, pkg/sftp |
| Agent | Go, Docker Engine API, gopsutil, Traefik |
| Contract | gRPC and Protocol Buffers (buf) |
| Data | SQLite (modernc, pure Go), sqlc, embedded migrations |
| Frontend | React 19, TypeScript, Vite, xterm.js |
| DNS | libdns (Cloudflare, OVH, Gandi, Porkbun) |
| Delivery | Multi-stage Dockerfile, GitHub Actions, multi-arch images (amd64, arm64) on GHCR |

## Quick start

Requires Docker with Compose v2 on a Linux host.

```bash
git clone https://github.com/thomas-bsn/forgeyard.git && cd forgeyard
docker compose up -d --build
docker logs forgeyard   # setup token
```

Open `http://<server>:8080` and enter the setup token. The wizard creates the admin account, asks for the domain, the DNS provider and the reverse proxy in front of the machine, and can enable this machine as the first node: the `agent` service in the compose file then joins on its own. Updates, local overrides and the full documentation are below, in French.

## Documentation (FR)

Fonctionnement complet : [docs/](docs/README.md).

### Lancer

```bash
git clone https://github.com/thomas-bsn/forgeyard.git && cd forgeyard
docker compose up -d --build
docker logs forgeyard   # token de setup
```

Puis ouvrez http://<serveur>:8080.

### Mettre à jour

```bash
git pull
docker compose up -d --build
```

Les données sont conservées dans le volume `forgeyard-data`.

### Modifier sans conflit

Ne touchez ni à `docker-compose.yml` ni au `Dockerfile` : utilisez des copies ignorées par git.

```bash
cp docker-compose.override.example.yml docker-compose.override.yml   # ports, variables…
cp Dockerfile Dockerfile.local                                       # changements de l'image
```

Pour construire depuis `Dockerfile.local`, ajoutez dans `docker-compose.override.yml` :

```yaml
services:
  forgeyard:
    build:
      dockerfile: Dockerfile.local
```

## Technical highlights

### Reconciliation by spec hash

Every app container carries a `forgeyard.spec` label: a hash of its image, port, variables, address, memory, network mode and a generation counter bumped on each redeploy. The agent compares labels with the desired state instead of diffing container configs, so a reconnect, a crash of the agent or a container deleted by hand repairs itself on the next pass. Compose services are created only once their dependencies are started, healthy or completed; a service still waiting is retried two seconds later without blocking other apps. See [the agent](docs/nodes/agent.md#réconciliation).

### Joining a node without trusting the network

Forgeyard runs its own CA. The join command carries a one-hour, single-use token and the CA fingerprint; the agent checks the fingerprint before sending the token, then receives a certificate and connects over TLS 1.3 with mutual authentication. A removed node's certificate is refused on reconnect. Tokens are 256 random bits and only their SHA-256 is stored. See [join](docs/nodes/join.md) and [security](docs/security/README.md).

### Agents that update themselves

Each binary embeds the commit it was built from, and CI publishes `forgeyard-agent:sha-<commit>` for every commit on `main`. An agent on another commit pulls the server's image and starts a short-lived container of it (`forgeyard-agent replace`) that recreates the agent container identically with the new image; if the new version does not stay up for five seconds, the old one comes back. Apps are not touched. See [the agent](docs/nodes/agent.md#mise-à-jour).

### Zero-downtime deploys without an orchestrator

On redeploy, the agent starts the new container next to the old one and waits until it is healthy (its `HEALTHCHECK`, or five seconds without restart, 90 seconds at most) before switching the Traefik route and removing the old one. If the new version fails, the old one keeps serving. The trade-off is explicit: apps with volumes are stopped first, because two PostgreSQL instances on the same files corrupt them. See [apps](docs/apps/README.md#déploiement-sans-coupure).

![Redeploying an app while its page keeps answering](.github/assets/redeploy.gif)

### Secrets and the SSH gateway

DNS credentials, the Discord client secret and app variables are encrypted with AES-256-GCM, using the setting name as associated data so a ciphertext cannot be moved to another field; the key can live outside the data volume. The SSH gateway accepts public keys only, opens session channels and the SFTP subsystem in the app's container through `docker exec`, and needs no `sshd` in any image. See [security](docs/security/README.md).

### Generated code checked in CI

gRPC stubs (`internal/agentpb`) and SQL accessors (`internal/store/db`) are generated by buf and sqlc and committed. A CI job regenerates them and fails if the diff is not empty, so `proto/` and the SQL files cannot drift from the code that uses them.

## How it was built

I wrote the documentation in `docs/` alongside the code and kept it as the reference for each feature, with a [glossary](GLOSSARY.md) for domain terms and ADRs in `docs/adr/` for decisions with lasting consequences. Larger features, such as bind mount requests, start as a design and a spec with acceptance tests before any code. I used AI coding agents for implementation and review, with the docs and the glossary as their context.

## Status and known limits

Versions 0.1 to 0.5 of the [roadmap](docs/roadmap.md) are mostly done; GitHub builds, rollbacks and CPU/RAM reservations are not.

- A compose project runs on a single node and exposes one service.
- CPU and memory history is kept in memory and resets when the server restarts.
- No HTTP security headers (CSP, HSTS) and no ACME email for Let's Encrypt.
- All apps on a node share the `forgeyard` Docker network.
- Volumes do not follow an app moved to another node.
- The UI is in English by default, with French available from the account menu. The documentation and the ADRs are in French only.

## License

<!-- TODO: aucun fichier LICENSE dans le repo -->
