"""Shared helpers for the load and failover tests: Keycloak login, REST calls, stats."""
import json
import statistics
import time
import urllib.parse
import urllib.request

GATEWAY = "http://localhost:8080"
KEYCLOAK = "http://localhost:8180/realms/taskapp/protocol/openid-connect/token"
USERS = ["alice", "bob", "carol", "dave"]


def login(user, password="password"):
    """Password grant, enabled on the dev realm only so scripts can log in headlessly."""
    data = urllib.parse.urlencode({"grant_type": "password", "client_id": "taskapp-web",
                                   "username": user, "password": password}).encode()
    with urllib.request.urlopen(KEYCLOAK, data=data, timeout=10) as r:
        return json.load(r)["access_token"]


def api(method, path, token, body=None):
    req = urllib.request.Request(GATEWAY + path, method=method,
                                 data=None if body is None else json.dumps(body).encode(),
                                 headers={"Authorization": f"Bearer {token}", "Content-Type": "application/json"})
    try:
        with urllib.request.urlopen(req, timeout=10) as r:
            raw = r.read()
            return r.status, (json.loads(raw) if raw else None)
    except urllib.error.HTTPError as e:
        raw = e.read()
        return e.code, (json.loads(raw) if raw else None)


def setup_project(tokens, name, n_tasks):
    owner = tokens["alice"]
    # A user row is created on that user's first authenticated request, so
    # every user calls /api/me before the owner can add them to the project.
    for u in USERS:
        st, _ = api("GET", "/api/me", tokens[u])
        assert st == 200, f"/api/me for {u}: {st}"
    st, p = api("POST", "/api/projects", owner, {"name": name})
    assert st == 201, f"create project: {st} {p}"
    for u in USERS[1:]:
        st, body = api("POST", f"/api/projects/{p['id']}/members", owner, {"username": u, "role": "editor"})
        assert st in (200, 201), f"add member {u}: {st} {body}"
    tasks = [api("POST", f"/api/projects/{p['id']}/tasks", owner, {"title": f"Task {i}"})[1] for i in range(n_tasks)]
    return p["id"], tasks


def ws_url(project_id, token):
    return f"ws://localhost:8080/ws/projects/{project_id}?token={token}"


def summarize(values):
    if not values:
        return {"count": 0}
    v = sorted(values)
    pick = lambda q: v[min(len(v) - 1, int(q * len(v)))]
    return {"count": len(v), "mean": round(statistics.fmean(v), 2), "p50": round(pick(0.50), 2),
            "p95": round(pick(0.95), 2), "p99": round(pick(0.99), 2), "max": round(v[-1], 2)}


def now_ms():
    return time.time() * 1000
