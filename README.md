# Collaborative Task Manager

A real-time kanban board for teams. When anyone changes a task, every open browser sees the change within milliseconds, and the board keeps working when a backend replica dies.

- **Go API** (gin, sqlx, Postgres) with **optimistic concurrency**. Two people saving the same task at the same moment can't overwrite each other. One save wins and the other gets a `409` with the current task.
- **Live updates over WebSockets**, fanned out through **Redis pub/sub**, so a change made on one replica reaches browsers connected to the other.
- **Keycloak (OIDC)** login with PKCE. The API verifies RS256 tokens against Keycloak's JWKS (issuer, audience and expiry are required). Roles are set **per project**: owner, editor or viewer.
- **Two stateless replicas behind nginx.** If one is killed, clients reconnect to the other within about a second and reload anything they missed.
- **Attachments** are stored in S3-compatible storage (SeaweedFS in Compose).
- **Angular** frontend (standalone components, signals) with drag and drop, task details, comments and attachments.

![Board](docs/screenshots/board.png)

## Measured results

These come from the scripts in [`loadtest/`](loadtest/), and the raw output is in [`results/`](results/). Everything ran on one 4-vCPU / 16 GB VM: the whole Compose stack plus the load generator. On separate machines the numbers would be better.

### Live-update latency

One writer edits tasks at 20 per second. N WebSocket clients connect through nginx, about half to each replica. Every client records when each update arrives.

| Clients | Edits | Deliveries | Delivered | Edit → screen p50 | p95 | p99 |
|---:|---:|---:|---:|---:|---:|---:|
| 100 | 589 | 58,900 | 100% | 9.7 ms | 14.0 ms | 17.6 ms |
| 500 | 581 | 290,500 | 100% | 22.0 ms | 31.2 ms | 35.3 ms |
| 1,000 | 558 | 558,000 | 100% | 35.1 ms | 52.0 ms | 59.4 ms |

"Edit → screen" runs from just before the writer sends the `PATCH` until the event arrives at the client. It covers the HTTP round trip, the Postgres write, the Redis publish, and the WebSocket fan-out from both replicas.

### Killing a replica under load

[`failover.py`](loadtest/failover.py) connects clients that behave like the Angular app: they reconnect with backoff, then reload the board. Edits run at 20 per second throughout. Ten seconds in, the script sends `SIGKILL` to `task-svc-2`, and restarts it about 16 seconds later.

| Clients | Sockets dropped | Reconnected | Reconnect p50 | p95 | max | Failed writes | Stale boards at end |
|---:|---:|---:|---:|---:|---:|---:|---:|
| 200 | 101 | 101 | 0.74 s | 1.03 s | 1.03 s | 0 | 0 |
| 1,000 | 500 | 500 | 0.63 s | 1.05 s | 1.07 s | 0 | 0 |

"Stale boards at end" compares every client's view of every task with the database after the run.

The first version of this test showed a p95 reconnect of 2.3 s. A killed container never answers TCP, so nginx waited out its 2 s connect timeout before trying the other replica. Cutting `proxy_connect_timeout` to 500 ms (a healthy replica on the Compose network accepts in under a millisecond) brought the p95 down to about 1 s.

## Architecture

```
 Browser (Angular) ──HTTPS/WSS──▶ nginx gateway ──┬──▶ task-svc-1 ─┐
        │                         (static files,  └──▶ task-svc-2 ─┤
        │                          load balancing)                 ├──▶ Postgres  (tasks, members, versions)
        └──── OIDC login ───▶ Keycloak ◀── JWKS ───────────────────┤
                                                                   ├──▶ Redis     (pub/sub: project:<id>)
                                                                   └──▶ SeaweedFS (attachments, S3 API)
```

**Writes.** `PATCH /api/tasks/:id` carries the `version` the client last saw. The update is a single compare-and-set: `UPDATE ... WHERE id = $1 AND version = $2`. If no row matches, someone else saved first, and the API returns `409` with the current task, so the UI can show it. Under test, 20 concurrent PATCHes against the same version produce exactly 1 success and 19 conflicts.

**Live updates.** After a successful write, the replica publishes the event to `project:<id>` in Redis. Each replica holds one `PSUBSCRIBE project:*` and forwards each event to its own sockets for that project. Replicas don't need to know about each other. A slow client gets dropped instead of blocking the others.

**Ordering and duplicates.** The browser applies a task only if its version is at least the one it already has. A late echo of its own change, or an event that arrives after a resync, is ignored.

**Reconnects.** If the socket drops, the client retries with backoff (250 ms, doubling, up to 5 s). nginx routes it to a healthy replica, and after the `hello` the board reloads its tasks. That way, nothing published while it was disconnected is lost for good.

**Auth.** The WebSocket takes the access token as a query parameter (browsers can't set headers on WebSockets). The server checks it and the user's project membership before upgrading, and closes with `4401`/`4403` otherwise. The client doesn't retry on those codes. Users are created in Postgres on their first authenticated request, from the token's claims.

### Design notes

- **Why not ZooKeeper?** An earlier version of this project used it. Here the replicas are stateless and every write goes to Postgres, so there is no leader to elect and no shared state to coordinate. Availability comes from running two replicas behind the gateway, and Redis connects their live-update streams.
- **Optimistic, not locking.** Edits are short and conflicts are rare, so a version check is cheaper than holding locks, and it fits HTTP's request/response model.
- **Built from an earlier version.** This project started from an earlier Go codebase of mine: user and task services behind a KrakenD gateway, with shared-secret JWTs. I kept Go, Postgres and the gateway idea. I replaced shared-secret tokens with Keycloak-issued RS256 tokens and added the real-time layer, per-project roles, concurrency control and the tests.

## Screenshots

| | |
|---|---|
| ![Projects](docs/screenshots/projects.png) Projects, with your role in each | ![Task](docs/screenshots/task-panel.png) Task details, comments and attachments |
| ![Live update](docs/screenshots/live-update.png) Another user moved "Accessibility audit", and the board updated live | ![Conflict](docs/screenshots/conflict.png) Saving over someone else's newer change shows their version instead |

[`scripts/screenshots.py`](scripts/screenshots.py) regenerates them with a headless browser against the running stack.

## Running it

Requirements: Docker with Compose v2.

```bash
docker compose up -d --build --wait
```

Open http://localhost:8080 and sign in as `alice`, `bob`, `carol` or `dave` (password `password`). Use two browsers with different users to watch live updates. Keycloak's admin console is at http://localhost:8180 (`admin` / `admin`).

### Tests

```bash
cd task-svc && go test ./...                  # 12 integration tests (20 cases), real Postgres + Redis via testcontainers
cd frontend && npm ci && npx ng test --watch=false   # 15 unit tests (store, live socket, auth interceptor)
```

The Go tests cover token validation (including rejecting HS256 tokens and tokens with the wrong audience or issuer), the permissions for each role, the last-owner guard, conflict handling under concurrent writes, attachments, live events, cross-replica delivery and WebSocket rejection.

### Load and failover tests

```bash
python -m venv .venv && . .venv/bin/activate && pip install -r loadtest/requirements.txt
python loadtest/latency.py  --clients 500 --rate 20 --duration 30
python loadtest/failover.py --clients 1000 --rate 20 --duration 40 --kill-after 10
```

CI runs the Go and frontend tests, then brings up the full stack and runs both scripts with 200 clients.

## Layout

```
task-svc/     Go API: auth, store, realtime hub, attachments, migrations
frontend/     Angular app + nginx gateway config
deploy/       Keycloak realm (users, client, audience mapper)
loadtest/     latency and failover scripts
results/      raw JSON from the runs above
scripts/      screenshot generator
```

## API

| Method | Path | Role |
|---|---|---|
| GET | `/api/me` | any |
| GET, POST | `/api/projects` | any (creator becomes owner) |
| GET, DELETE | `/api/projects/:id` | member / owner |
| GET, POST | `/api/projects/:id/members` | member / owner |
| DELETE | `/api/projects/:id/members/:userId` | owner |
| GET, POST | `/api/projects/:id/tasks` | member / editor |
| GET, PATCH, DELETE | `/api/tasks/:id` | member / editor |
| GET, POST | `/api/tasks/:id/comments` | member / editor |
| GET, POST | `/api/tasks/:id/attachments` | member / editor |
| GET | `/api/attachments/:id/download` | member |
| WS | `/ws/projects/:id?token=…` | member |
