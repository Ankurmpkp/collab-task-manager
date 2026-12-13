# Frontend

Angular app for the task board: Keycloak login (PKCE), projects, a kanban board with drag and drop,
a task panel with comments and attachments, and live updates over a WebSocket.

```bash
npm ci
npx ng test --watch=false   # unit tests (vitest)
npx ng serve                # dev server on :4200, proxies /api and /ws to the gateway on :8080
```

In Docker Compose this is built into the `gateway` image, where nginx serves it and load-balances
`/api` and `/ws` across the two task-svc replicas (see `nginx.conf`).
