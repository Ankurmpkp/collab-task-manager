#!/usr/bin/env python3
"""Seeds a demo project and takes the README screenshots with a headless browser.

Wipes the projects in the local compose database first, so only run it against the demo stack.

Needs the compose stack running and `pip install -r scripts/requirements.txt` (uses an installed Chrome via
CHROME, or Playwright's own Chromium if CHROME is unset).

  python scripts/screenshots.py
"""
import os
import subprocess
import sys

from playwright.sync_api import sync_playwright

sys.path.insert(0, os.path.join(os.path.dirname(__file__), "..", "loadtest"))
from common import USERS, api, login, setup_project  # noqa: E402

OUT = os.path.join(os.path.dirname(__file__), "..", "docs", "screenshots")
APP = "http://localhost:8080"

TASKS = [
    ("Design landing page hero", "done", "bob"), ("Write pricing copy", "done", "carol"),
    ("Set up CDN and TLS", "doing", "dave"), ("Hook up signup form to CRM", "doing", "bob"),
    ("Load-test checkout page", "todo", "alice"), ("Accessibility audit", "todo", "carol"),
    ("Launch announcement email", "todo", None),
]


def reset():
    root = os.path.join(os.path.dirname(os.path.abspath(__file__)), "..")
    subprocess.run(["docker", "compose", "exec", "-T", "postgres", "psql", "-U", "taskapp", "-d", "taskapp",
                    "-c", "TRUNCATE projects CASCADE"], cwd=root, check=True, stdout=subprocess.DEVNULL)


def seed():
    reset()
    tokens = {u: login(u) for u in USERS}
    for name in ("Mobile app 2.0", "Q1 hiring"):
        api("POST", "/api/projects", tokens["alice"], {"name": name})
    _, other = api("POST", "/api/projects", tokens["bob"], {"name": "Data platform migration"})
    api("POST", f"/api/projects/{other['id']}/members", tokens["bob"], {"username": "alice", "role": "viewer"})
    pid, _ = setup_project(tokens, "Website launch", 0)
    _, members = api("GET", f"/api/projects/{pid}/members", tokens["alice"])
    ids = {m["user"]["email"].split("@")[0]: m["user"]["id"] for m in members}
    tasks = []
    for title, status, who in TASKS:
        _, t = api("POST", f"/api/projects/{pid}/tasks", tokens["alice"], {"title": title})
        patch = {"status": status, "version": t["version"], "assignee_id": ids.get(who)}
        if title.startswith("Set up CDN"):
            patch.update(description="Terminate TLS at the edge, cache static assets for 1 day.", due_date="2026-12-18")
        _, t = api("PATCH", f"/api/tasks/{t['id']}", tokens["alice"], patch)
        tasks.append(t)
    cdn = next(t for t in tasks if t["title"].startswith("Set up CDN"))
    api("POST", f"/api/tasks/{cdn['id']}/comments", tokens["dave"], {"body": "Certs issued, waiting on DNS."})
    api("POST", f"/api/tasks/{cdn['id']}/comments", tokens["alice"], {"body": "Thanks! Ping me when it propagates."})
    return pid, tasks, tokens


def sign_in(page, user):
    page.goto(APP)
    page.wait_for_selector("#username")
    page.fill("#username", user)
    page.fill("#password", "password")
    page.click("#kc-login")
    page.wait_for_url(f"{APP}/**")


def main():
    pid, tasks, tokens = seed()
    blocked = {"task": None}
    with sync_playwright() as p:
        browser = p.chromium.launch(executable_path=os.environ.get("CHROME") or None)
        page = browser.new_page(viewport={"width": 1400, "height": 860}, device_scale_factor=2)

        # Pass WebSocket traffic through, but optionally drop updates for one task so this
        # browser keeps a stale copy (used to show the conflict notice).
        def ws_handler(ws):
            server = ws.connect_to_server()
            def from_server(msg):
                if blocked["task"] and f'"id":{blocked["task"]},' in msg and "task.updated" in msg:
                    return
                ws.send(msg)
            server.on_message(from_server)
        page.route_web_socket("**/ws/**", ws_handler)

        sign_in(page, "alice")
        page.wait_for_selector(".cards a")
        page.screenshot(path=f"{OUT}/projects.png")

        page.goto(f"{APP}/projects/{pid}")
        page.wait_for_selector(".live.live")
        page.wait_for_selector(".card")
        page.screenshot(path=f"{OUT}/board.png")

        page.click("text=Set up CDN and TLS")
        page.wait_for_selector(".panel .comments li")
        page.screenshot(path=f"{OUT}/task-panel.png")

        # Live update from another user: bob moves a card, alice's board follows.
        acc = next(t for t in tasks if t["title"] == "Accessibility audit")
        page.click(".panel .close")
        api("PATCH", f"/api/tasks/{acc['id']}", tokens["carol"], {"status": "doing", "version": acc["version"]})
        page.wait_for_function("""() => [...document.querySelectorAll('.column')][1].innerText.includes('Accessibility audit')""")
        page.screenshot(path=f"{OUT}/live-update.png")

        # Conflict: bob renames a task while alice's copy is stale; alice's edit gets a 409.
        email = next(t for t in tasks if t["title"] == "Launch announcement email")
        blocked["task"] = email["id"]
        api("PATCH", f"/api/tasks/{email['id']}", tokens["bob"], {"title": "Launch email (send Tue 9am)", "version": email["version"]})
        page.click("text=Launch announcement email")
        page.fill(".panel .title-input", "Launch announcement + blog post")
        page.press(".panel .title-input", "Enter")
        page.locator(".panel .title-input").blur()
        page.wait_for_selector(".notice")
        page.screenshot(path=f"{OUT}/conflict.png")
        browser.close()
    print("saved to", os.path.abspath(OUT))


if __name__ == "__main__":
    main()
