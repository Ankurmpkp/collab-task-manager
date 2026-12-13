#!/usr/bin/env python3
"""Replica failover: SIGKILL one task-svc replica while clients are connected and edits keep flowing.

CLIENTS WebSocket clients connect through the gateway (about half land on each replica) and
behave like the Angular app: when their socket drops they reconnect with backoff and, once
the new `hello` arrives, reload the task list to pick up anything they missed. One writer
PATCHes tasks at RATE/s the whole time. KILL_AFTER seconds in, the script SIGKILLs task-svc-2,
and restarts it RESTART_AFTER seconds later.

At the end it checks:
  - every client that lost its socket reconnected (and how long it took)
  - writes the gateway failed, and whether a retry got them through
  - every client's view of every task matches the database (nothing missed for good)

  python loadtest/failover.py --clients 200 --rate 20 --duration 40 --kill-after 10
"""
import argparse
import asyncio
import collections
import json
import os
import random
import subprocess
import time

import websockets

from common import USERS, api, login, now_ms, setup_project, summarize, ws_url

KILLED = "task-svc-2"


def compose(*args):
    root = os.path.join(os.path.dirname(os.path.abspath(__file__)), "..")
    subprocess.run(["docker", "compose", *args], cwd=root, check=True,
                   stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL)


async def client(idx, project_id, token, stats, ready, stop):
    view = {}          # task id -> version this client has seen
    first = True
    dropped_at = None
    backoff = 0.2
    while not stop.is_set():
        try:
            async with websockets.connect(ws_url(project_id, token), max_queue=None, open_timeout=10) as ws:
                hello = json.loads(await ws.recv())
                if first:
                    stats["initial_replica"][hello["replica"]] += 1
                    first = False
                    ready.release()
                if dropped_at is not None:
                    stats["reconnect_ms"].append(now_ms() - dropped_at)
                    stats["reconnected_to"][hello["replica"]] += 1
                    dropped_at = None
                backoff = 0.2
                # Resync, as the app does after every (re)connect.
                loop = asyncio.get_running_loop()
                status, tasks = await loop.run_in_executor(None, api, "GET", f"/api/projects/{project_id}/tasks", token)
                if status == 200:
                    for t in tasks:
                        view[t["id"]] = max(view.get(t["id"], 0), t["version"])
                else:
                    stats["resync_failed"] += 1
                while not stop.is_set():
                    try:
                        raw = await asyncio.wait_for(ws.recv(), timeout=0.5)
                    except asyncio.TimeoutError:
                        continue
                    e = json.loads(raw)
                    if e["kind"] == "task.updated":
                        d = e["data"]
                        view[d["id"]] = max(view.get(d["id"], 0), d["version"])
        except (OSError, websockets.ConnectionClosed, websockets.InvalidStatus, asyncio.TimeoutError):
            if first:
                raise
            if dropped_at is None:
                dropped_at = now_ms()
                stats["drops"] += 1
            await asyncio.sleep(backoff + random.random() * 0.1)
            backoff = min(backoff * 2, 2.0)
    stats["views"][idx] = view


async def writer(token, tasks, rate, duration, stats):
    versions = {t["id"]: t["version"] for t in tasks}
    loop = asyncio.get_running_loop()
    end = time.monotonic() + duration
    interval = 1 / rate
    while time.monotonic() < end:
        started = time.monotonic()
        tid = random.choice(list(versions))
        v = versions[tid]
        body = {"title": f"edit {v + 1}", "version": v}
        status, resp = await loop.run_in_executor(None, api_safe, "PATCH", f"/api/tasks/{tid}", token, body)
        if status != 200:
            stats["gateway_errors"].append({"t": round(time.monotonic() - stats["t0"], 2), "status": status})
            # One retry, as the app would. The version check makes this safe: if the first
            # attempt did land, the retry gets 409 and the current task back.
            status, resp = await loop.run_in_executor(None, api_safe, "PATCH", f"/api/tasks/{tid}", token, body)
            if status == 409 and resp and resp.get("current"):
                resp = resp["current"]
                status = 200
                stats["retry_found_applied"] += 1
        if status == 200:
            versions[tid] = resp["version"]
            stats["writes_ok"] += 1
        else:
            stats["writes_lost"] += 1
        await asyncio.sleep(max(0, interval - (time.monotonic() - started)))


def api_safe(method, path, token, body=None):
    try:
        return api(method, path, token, body)
    except Exception as e:  # connection reset etc.
        return f"error: {type(e).__name__}", None


async def chaos(kill_after, restart_after, stats):
    await asyncio.sleep(kill_after)
    stats["killed_at_s"] = round(time.monotonic() - stats["t0"], 2)
    compose("kill", "-s", "SIGKILL", KILLED)
    await asyncio.sleep(restart_after)
    compose("start", KILLED)
    stats["restarted_at_s"] = round(time.monotonic() - stats["t0"], 2)


async def main():
    ap = argparse.ArgumentParser()
    ap.add_argument("--clients", type=int, default=200)
    ap.add_argument("--rate", type=float, default=20)
    ap.add_argument("--duration", type=float, default=40)
    ap.add_argument("--kill-after", type=float, default=10)
    ap.add_argument("--restart-after", type=float, default=15)
    ap.add_argument("--out", default=None)
    args = ap.parse_args()

    tokens = {u: login(u) for u in USERS}
    project_id, tasks = setup_project(tokens, f"failover-{int(time.time())}", 20)
    stats = {"initial_replica": collections.Counter(), "reconnected_to": collections.Counter(),
             "reconnect_ms": [], "drops": 0, "resync_failed": 0, "views": {},
             "gateway_errors": [], "retry_found_applied": 0, "writes_ok": 0, "writes_lost": 0}
    stop, ready = asyncio.Event(), asyncio.Semaphore(0)
    conns = [asyncio.create_task(client(i, project_id, tokens[USERS[i % len(USERS)]], stats, ready, stop))
             for i in range(args.clients)]
    for _ in range(args.clients):
        await asyncio.wait_for(ready.acquire(), timeout=60)
    print(f"{args.clients} clients connected: {dict(stats['initial_replica'])}")

    stats["t0"] = time.monotonic()
    await asyncio.gather(writer(tokens["alice"], tasks, args.rate, args.duration, stats),
                         chaos(args.kill_after, args.restart_after, stats))
    await asyncio.sleep(3)
    stop.set()
    await asyncio.gather(*conns, return_exceptions=True)

    _, final = api("GET", f"/api/projects/{project_id}/tasks", tokens["alice"])
    truth = {t["id"]: t["version"] for t in final}
    stale = [i for i, v in stats["views"].items() if any(v.get(k) != ver for k, ver in truth.items())]

    result = {
        "clients": args.clients, "rate_per_s": args.rate, "duration_s": args.duration,
        "killed": KILLED, "killed_at_s": stats.get("killed_at_s"), "restarted_at_s": stats.get("restarted_at_s"),
        "initial_replicas": dict(stats["initial_replica"]),
        "sockets_dropped": stats["drops"],
        "reconnected": len(stats["reconnect_ms"]),
        "reconnected_to": dict(stats["reconnected_to"]),
        "reconnect_ms": summarize(stats["reconnect_ms"]),
        "resync_failed": stats["resync_failed"],
        "writes_ok": stats["writes_ok"],
        "writes_failed_at_gateway": len(stats["gateway_errors"]),
        "gateway_errors": stats["gateway_errors"][:20],
        "retry_found_already_applied": stats["retry_found_applied"],
        "writes_lost_after_retry": stats["writes_lost"],
        "clients_with_stale_view_at_end": len(stale),
    }
    print(json.dumps(result, indent=2))
    if args.out:
        os.makedirs(os.path.dirname(args.out), exist_ok=True)
        with open(args.out, "w") as f:
            json.dump(result, f, indent=2)
    ok = (result["reconnected"] == result["sockets_dropped"] and result["writes_lost_after_retry"] == 0
          and not stale and result["sockets_dropped"] > 0)
    print("PASS" if ok else "FAIL")
    return 0 if ok else 1


if __name__ == "__main__":
    raise SystemExit(asyncio.run(main()))
