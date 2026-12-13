#!/usr/bin/env python3
"""Live-update latency: how long a task change takes to reach every connected browser.

Opens CLIENTS WebSocket connections through the nginx gateway (so they spread over both
replicas), then one writer PATCHes tasks at RATE updates/s for DURATION seconds. For every
update, every client records:

  end-to-end: from just before the writer sent the PATCH until the event arrived
  fan-out:    from when the server published the event until it arrived

and the script checks every client received every update.

  python loadtest/latency.py --clients 200 --rate 20 --duration 30
"""
import argparse
import asyncio
import collections
import json
import os
import random
import time

import websockets

from common import USERS, api, login, now_ms, setup_project, summarize, ws_url


async def client(project_id, token, sent_times, stats, ready, stop):
    async with websockets.connect(ws_url(project_id, token), max_queue=None, open_timeout=30) as ws:
        hello = json.loads(await ws.recv())
        stats["replicas"][hello["replica"]] += 1
        ready.release()
        while not stop.is_set():
            try:
                raw = await asyncio.wait_for(ws.recv(), timeout=0.5)
            except asyncio.TimeoutError:
                continue
            arrived = now_ms()
            e = json.loads(raw)
            if e["kind"] != "task.updated":
                continue
            key = (e["data"]["id"], e["data"]["version"])
            stats["received"] += 1
            stats["fanout"].append(arrived - e["sent_at_ms"])
            if key in sent_times:
                stats["e2e"].append(arrived - sent_times[key])


async def writer(token, tasks, rate, duration, sent_times, stats):
    versions = {t["id"]: t["version"] for t in tasks}
    loop = asyncio.get_running_loop()
    end = time.monotonic() + duration
    interval = 1 / rate
    while time.monotonic() < end:
        started = time.monotonic()
        tid = random.choice(list(versions))
        v = versions[tid]
        sent_times[(tid, v + 1)] = now_ms()
        status, body = await loop.run_in_executor(
            None, api, "PATCH", f"/api/tasks/{tid}", token, {"title": f"edit {v + 1}", "version": v})
        if status == 200:
            versions[tid] = body["version"]
            stats["writes_ok"] += 1
        else:
            stats["writes_failed"] += 1
        await asyncio.sleep(max(0, interval - (time.monotonic() - started)))


async def main():
    ap = argparse.ArgumentParser()
    ap.add_argument("--clients", type=int, default=100)
    ap.add_argument("--rate", type=float, default=20)
    ap.add_argument("--duration", type=float, default=30)
    ap.add_argument("--out", default=None)
    args = ap.parse_args()

    tokens = {u: login(u) for u in USERS}
    project_id, tasks = setup_project(tokens, f"latency-{int(time.time())}", 20)
    stats = {"replicas": collections.Counter(), "received": 0, "fanout": [], "e2e": [],
             "writes_ok": 0, "writes_failed": 0}
    sent_times, stop, ready = {}, asyncio.Event(), asyncio.Semaphore(0)

    conns = [asyncio.create_task(client(project_id, tokens[USERS[i % len(USERS)]], sent_times, stats, ready, stop))
             for i in range(args.clients)]
    for _ in range(args.clients):
        await asyncio.wait_for(ready.acquire(), timeout=60)
    print(f"{args.clients} clients connected: {dict(stats['replicas'])}")

    await writer(tokens["alice"], tasks, args.rate, args.duration, sent_times, stats)
    await asyncio.sleep(2)  # let the last events land
    stop.set()
    await asyncio.gather(*conns, return_exceptions=True)

    expected = stats["writes_ok"] * args.clients
    result = {
        "clients": args.clients, "rate_per_s": args.rate, "duration_s": args.duration,
        "replicas": dict(stats["replicas"]),
        "writes_ok": stats["writes_ok"], "writes_failed": stats["writes_failed"],
        "deliveries_expected": expected, "deliveries_received": stats["received"],
        "delivery_ratio": round(stats["received"] / expected, 6) if expected else None,
        "end_to_end_ms": summarize(stats["e2e"]),
        "fanout_ms": summarize(stats["fanout"]),
    }
    print(json.dumps(result, indent=2))
    if args.out:
        os.makedirs(os.path.dirname(args.out), exist_ok=True)
        with open(args.out, "w") as f:
            json.dump(result, f, indent=2)
    return 0 if stats["received"] == expected and stats["writes_failed"] == 0 else 1


if __name__ == "__main__":
    raise SystemExit(asyncio.run(main()))
