"""Fills an empty Idaten with a team, people, conversation, a board, a playbook run and upgrades. Does nothing twice."""
import datetime as dt
import json
import os
import re
import time
import urllib.error
import urllib.request

HERE = os.path.dirname(os.path.abspath(__file__))
BASE = "http://127.0.0.1:8090"
with open(os.path.join(HERE, ".env")) as f:
    ORIGIN = re.search(r"^PUBLIC_URL=(\S+)", f.read(), re.M)[1]
with open(os.path.join(HERE, "passwords.txt")) as f:
    PEOPLE = dict(line.split() for line in f)
NAMES = {"jared": "Jared", "alice": "Alice Nguyen", "bob": "Bob Reyes", "carol": "Carol Osei"}


class Person:
    def __init__(self, name):
        self.cookie = ""
        self.call("POST", "/auth/local", {"username": name, "password": PEOPLE[name]})
        self.id = self.call("PATCH", "/me", {"displayName": NAMES[name]})["id"]

    def call(self, method, path, body=None):
        headers = {"Content-Type": "application/json", "Origin": ORIGIN, "Cookie": self.cookie}
        req = urllib.request.Request(BASE + "/api/v1" + path, method=method, headers=headers,
                                     data=None if body is None else json.dumps(body).encode())
        try:
            with urllib.request.urlopen(req, timeout=20) as res:
                if res.headers.get_all("Set-Cookie") and not self.cookie:
                    self.cookie = "; ".join(c.split(";")[0] for c in res.headers.get_all("Set-Cookie"))
                raw = res.read()
        except urllib.error.HTTPError as e:
            raise SystemExit("%s %s: %s %s" % (method, path, e.code, e.read().decode()[:400]))
        return json.loads(raw) if raw else None


def stamp(**k):
    return (dt.datetime.now(dt.timezone.utc) + dt.timedelta(**k)).strftime("%Y-%m-%dT%H:%M:%SZ")


for _ in range(30):
    try:
        urllib.request.urlopen(BASE + "/api/v1/public", timeout=5)
        break
    except OSError:
        time.sleep(1)

p = {n: Person(n) for n in PEOPLE}
jared, alice, bob, carol = (p[n] for n in ("jared", "alice", "bob", "carol"))
if any(t["slug"] == "platform" for t in jared.call("GET", "/teams")["items"]):
    raise SystemExit("already filled")

for who, token in ((jared, "alice-pat"), (alice, "alice-pat"), (bob, "bob-pat")):
    who.call("PUT", "/jira/account", {"token": token})

everyone = [alice.id, bob.id, carol.id]
team = jared.call("POST", "/teams", {"name": "Platform", "slug": "platform", "open": True})["id"]
jared.call("POST", "/teams/%s/members" % team, {"userIds": everyone})
channel = {n: jared.call("POST", "/teams/%s/channels" % team, {"name": n, "kind": "public", "purpose": why, "memberIds": everyone})["id"]
           for n, why in (("upgrades", "One thread for each upgrade"), ("platform-help", "Questions about the clusters"), ("incidents", "What is broken right now"))}


def say(who, where, body, root=None, **more):
    return who.call("POST", "/channels/%s/messages" % channel.get(where, where), dict({"body": body, "rootId": root}, **more))["id"]


say(alice, "upgrades", "GitLab is on 17.11.4. We have to stop at 18.2 before we can go to 18.5, so plan on two windows per environment.")
say(bob, "upgrades", "I can hold the lab for dev this week. I'll set the pause before anyone touches dev1 or dev2.")
q = say(carol, "platform-help", "Has anybody seen `etcdserver: request timed out` on dev2 since this morning?")
say(bob, "platform-help", "Yes, the disk is slow. I moved the noisy neighbor off that host.", q)
say(carol, "platform-help", "That was it, latency is back under 10 ms.", q)
say(alice, "platform-help", "PLAT-9 is the ticket for the Vault root CA. @jared can you look at the plan before Friday?")
say(alice, "incidents", "Heads up: the ingress controller image has a critical CVE, see SEC-1. Please confirm you have read this.", priority="urgent", ackRequested=True)
say(bob, jared.call("POST", "/direct", {"userIds": [bob.id]})["id"], "Lab power maintenance is on Thursday from 8 to noon. Does that clash with anything of yours?")

b = alice.call("POST", "/teams/%s/boards" % team, {"name": "Platform work", "kind": "local", "columns": [
    {"id": "todo", "name": "To do"}, {"id": "doing", "name": "Doing"}, {"id": "done", "name": "Done", "done": True}]})
for title, col, who in (("Renew the registry certificate", "todo", bob), ("Write the dev2 restore runbook", "doing", carol),
                        ("Review the Vault upgrade plan", "todo", jared), ("Move Flux to OCI sources", "done", alice)):
    alice.call("POST", "/boards/%s/cards" % b["id"], {"title": title, "columnId": col, "assigneeId": who.id})

pb = alice.call("POST", "/teams/%s/playbooks" % team, {"name": "GitLab upgrade window", "description": "What we do in every window", "definition": {
    "checklists": [{"name": "Before", "tasks": [{"title": "Take a backup and test that it opens"}, {"title": "Tell the teams", "assignee": "owner"}]},
                   {"name": "After", "tasks": [{"title": "Check that background migrations have finished"}, {"title": "Run the smoke tests"}]}],
    "channel": {"mode": "existing", "channelId": channel["upgrades"], "private": False, "inviteUserIds": [], "inviteGroupIds": []},
    "severities": [], "updateEveryMinutes": None, "broadcastChannelIds": [], "retrospectiveTemplate": "", "createJira": None, "triggerPhrases": [], "welcome": ""}})
alice.call("POST", "/playbooks/%s/runs" % pb["id"], {"name": "GitLab 18.2 on dev", "summary": "First of two windows", "ownerId": jared.id})

flow = jared.call("GET", "/teams/%s/upgrades" % team)["flow"]
stage = dict(pauseName="PAUSE", upgradeRole="Kubernetes lead", signoffs=[])
jared.call("PUT", "/teams/%s/upgrade-flow" % team, {
    "version": flow["version"], "approvedStatuses": ["Approved", "In Review"], "ticketRole": "Overall lead", "approvedRole": "Overall lead", "channelId": channel["upgrades"],
    "roles": [{"name": "Overall lead", "userIds": [jared.id, alice.id]}, {"name": "Lab manager", "userIds": [bob.id]}, {"name": "Kubernetes lead", "userIds": [carol.id]}],
    "stages": [dict(stage, id="dev", name="dev", environments=["dev1", "dev2"], pauseRole="Lab manager"), dict(stage, id="prod", name="prod", environments=[], pauseRole="Overall lead")]})
jared.call("PUT", "/teams/%s/running" % team, {"items": [{"environment": e, "app": a, "version": v} for e, a, v in (
    ("dev1", "GitLab", "18.2.0"), ("dev2", "GitLab", "17.11.4"), ("dev1", "Vault", "2.0.0"), ("dev2", "Vault", "2.0.0"), ("dev1", "Kubernetes", "1.32.9"), ("dev2", "Kubernetes", "1.32.9"))]})


def track(app, old, *path, ticket=""):
    return alice.call("POST", "/teams/%s/upgrades" % team, {"app": app, "fromVersion": old, "versions": path, "ticket": ticket})["id"]


def event(who, up, action, step, **more):
    who.call("POST", "/upgrades/%s/events" % up, dict(more, action=action, step=step))


gitlab = track("GitLab", "17.11.4", "18.2.0", "18.5.0", ticket="PLAT-16")
event(alice, gitlab, "done", "approved")
event(bob, gitlab, "done", "pause:dev", to=stamp(days=5))
vault = track("Vault", "1.19.5", "2.0.0", ticket="PLAT-17")  # dev reports it already, so Jared is next: the pause on prod
event(alice, vault, "done", "approved")
event(bob, vault, "done", "pause:dev", to=stamp(hours=6))
k8s = track("Kubernetes", "1.32.9", "1.33.5", "1.34.1", ticket="PLAT-1")
event(alice, k8s, "done", "approved")
event(bob, k8s, "blocked", "pause:dev", text="the demo on Thursday")
alice.call("POST", "/teams/%s/pauses" % team, {"stageId": "prod", "text": "Year-end freeze", "from": stamp(days=2), "to": stamp(days=6)})
print("filled")
