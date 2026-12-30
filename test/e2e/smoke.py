#!/usr/bin/env python3
"""Browser test of the critical path against a running Idaten: sign-in through Keycloak, team, post, thread, mention
to catch-up, search, Jira card, and a dropped connection.

    pip install playwright && playwright install chromium
    python3 test/e2e/smoke.py http://localhost:30097

It uses the development people alice (admin) and bob from test/keycloak/realm-dev.json; the password is read from that
file, or from SMOKE_PASSWORD. It makes one team of its own per run and leaves it behind, so do not aim it at production.
The Jira step runs only when SMOKE_JIRA_TOKEN and SMOKE_JIRA_KEY are set, for example alice-pat and PLAT-1 with
test/fakejira. Exit code 0 means every step passed and the browser reported no unexpected error."""
import json, os, pathlib, re, sys, time
from playwright.sync_api import expect, sync_playwright

BASE = (sys.argv[1] if len(sys.argv) > 1 else "http://localhost:30097").rstrip("/")
REALM = pathlib.Path(__file__).resolve().parent.parent / "keycloak" / "realm-dev.json"
RUN = format(int(time.time()), "x")[-6:]
TEAM = f"Smoke {RUN}"
WAIT = 15_000


def password():
    if os.environ.get("SMOKE_PASSWORD"):
        return os.environ["SMOKE_PASSWORD"]
    users = json.loads(REALM.read_text())["users"]
    return next(c["value"] for u in users if u["username"] == "alice" for c in u["credentials"])


class Person:
    def __init__(self, browser, name):
        self.name, self.errors, self.offline = name, [], False
        self.context = browser.new_context(viewport={"width": 1440, "height": 900})
        self.page = p = self.context.new_page()
        p.set_default_timeout(WAIT)
        p.on("pageerror", lambda e: self.errors.append(f"{name}: page error: {e}"))
        p.on("console", lambda m: self.note(m.text) if m.type == "error" else None)
        p.goto(BASE)
        p.locator("a.gate-btn").click()
        p.fill("#username", name)
        p.fill("#password", password())
        p.click("#kc-login")
        p.wait_for_selector(".side")

    def note(self, text):
        # Signed out, the first request is refused by design; while offline, failed requests are the point of the step.
        if not self.offline and "401" not in text:
            self.errors.append(f"{self.name}: console: {text[:300]}")

    def open_team(self):
        self.page.locator(".side-team").click()
        self.page.get_by_role("menuitem", name=re.compile("^" + TEAM)).click()

    def open_channel(self, name):
        self.page.locator(".side a[data-row]", has_text=name).first.click()
        expect(self.page.locator(".ch-name")).to_contain_text(name)

    def say(self, text, where=".main"):
        box = self.page.locator(f"{where} form.cmp-box textarea")
        box.fill(text)
        box.press("Enter")

    def message(self, text, where=".main"):
        return self.page.locator(f"{where} [data-mid]", has_text=text).last


def step(name):
    print(f"  ok  {name}", flush=True)


def new_team(p):
    if p.get_by_label("Team name").count():  # the first run of an empty server
        p.get_by_label("Team name").fill(TEAM)
        p.get_by_role("button", name="Create team").click()
        p.get_by_role("button", name="Finish setup").click()
        return
    p.locator(".side-team").click()
    p.get_by_role("menuitem", name="Join or create a team").click()
    dialog = p.get_by_role("dialog")
    dialog.get_by_label("Name", exact=True).fill(TEAM)
    dialog.get_by_role("button", name="Create team").click()
    expect(p.locator(".side-team")).to_contain_text(TEAM)


def main():
    with sync_playwright() as pw:
        browser = pw.chromium.launch()
        alice, bob = Person(browser, "alice"), Person(browser, "bob")
        step("sign in through Keycloak")

        new_team(alice.page)
        bob.page.reload()
        if bob.page.get_by_role("button", name=f"Join {TEAM}").count():
            bob.page.get_by_role("button", name=f"Join {TEAM}").click()
        else:
            bob.page.locator(".side-team").click()
            bob.page.get_by_role("menuitem", name="Join or create a team").click()
            bob.page.locator(".sh-browse-row", has_text=TEAM).get_by_role("button", name="Join").click()
        expect(bob.page.locator(".side-team")).to_contain_text(TEAM)
        step("create a team, and join it as someone else")

        alice.open_channel("General")
        bob.open_channel("General")
        alice.say(f"First light {RUN}")
        expect(bob.message(f"First light {RUN}")).to_be_visible()
        step("a message reaches the other person live")

        row = bob.message(f"First light {RUN}")
        row.locator("[data-row]").focus()
        bob.page.keyboard.press("r")
        bob.say(f"Answer {RUN}", ".panel")
        expect(alice.message(f"First light {RUN}")).to_contain_text("1 reply")
        step("a reply makes a thread")

        bob.page.locator(".side a", has_text="Threads").click()
        alice.say(f"@bob please check {RUN}")
        bob.page.locator(".side a", has_text="Catch up").click()
        entry = bob.page.locator(".cu-row", has_text=f"please check {RUN}")
        expect(entry).to_be_visible()
        entry.locator(".cu-main").click()
        bob.page.keyboard.press("e")
        expect(entry).to_have_count(0)
        step("a mention waits in Catch up, and E clears it")

        bob.page.goto(f"{BASE}/search?q=First+light+{RUN}")
        expect(bob.page.locator(".main").get_by_text(re.compile(RUN)).first).to_be_visible()
        step("search finds it")

        token, key = os.environ.get("SMOKE_JIRA_TOKEN"), os.environ.get("SMOKE_JIRA_KEY")
        if token and key:
            alice.page.goto(f"{BASE}/settings/jira")
            alice.page.get_by_label("Personal access token").fill(token)
            alice.page.get_by_role("button", name=re.compile("Link Jira account|Replace token")).click()
            expect(alice.page.get_by_text("Linked as")).to_be_visible()
            alice.open_team()
            alice.open_channel("General")
            alice.say(f"{key} is next {RUN}")
            expect(alice.message(f"is next {RUN}").locator(".wk-card")).to_contain_text(key)
            step("an issue key becomes a live Jira card")
        else:
            print("  --  Jira card: skipped, SMOKE_JIRA_TOKEN and SMOKE_JIRA_KEY are not set")

        bob.page.goto(BASE)
        bob.open_channel("General")
        bob.offline = True
        bob.context.set_offline(True)
        bob.say(f"Written offline {RUN}")
        alice.say(f"Sent meanwhile {RUN}")
        time.sleep(2)
        bob.context.set_offline(False)
        expect(alice.message(f"Written offline {RUN}")).to_be_visible(timeout=40_000)
        expect(bob.message(f"Sent meanwhile {RUN}")).to_be_visible(timeout=40_000)
        expect(bob.page.locator(".main [data-mid]", has_text=f"Written offline {RUN}")).to_have_count(1)
        step("after a dropped connection both sides have every message, once")

        errors = alice.errors + bob.errors
        browser.close()
    if errors:
        print("Unexpected browser errors:", *dict.fromkeys(errors), sep="\n  ")
        return 1
    print("Smoke test passed.")
    return 0


if __name__ == "__main__":
    sys.exit(main())
