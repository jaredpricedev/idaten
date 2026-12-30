"""Stages, roles, Jira links, three upgrades and two pauses, through the plugin's API. Safe to run again:
what already exists is left as it is, so steps marked during the demo stay marked."""
import datetime as dt
import json
import os

from mm import HERE, PLUGIN_ID, api, login, passwords, wait_up

API = "/plugins/%s/api/v1" % PLUGIN_ID
# (summary, description) of the tickets this demo adds to the fake Jira. The keys are what PLAT gives next.
TICKETS = {
    "GitLab": ("Upgrade GitLab to 18.5.0", "17.11.4 to 18.5.0, with the required stop at 18.2.0."),
    "Vault": ("Upgrade Vault to 2.0.0", "1.19.5 to 2.0.0. Take a raft snapshot first."),
}
FAKE_TOKENS = {"jared": "alice-pat", "alice": "alice-pat", "bob": "bob-pat", "carol": "alice-pat"}


def stamp(days=0, hours=0):
    t = dt.datetime.now(dt.timezone.utc) + dt.timedelta(days=days, hours=hours)
    return t.strftime("%Y-%m-%dT%H:%M:%SZ")


def jira(method, path, token, body=None):
    """The fake Jira is only on the compose network, so ask from inside a container."""
    from mm import compose
    code = ("import sys,json,urllib.request as u\n"
            "m,p,t,b=json.loads(sys.argv[1])\n"
            "r=u.Request('http://fakejira:8190/rest/api/2'+p,method=m,data=json.dumps(b).encode() if b else None,"
            "headers={'Authorization':'Bearer '+t,'Content-Type':'application/json'})\n"
            "print(u.urlopen(r,timeout=10).read().decode() or 'null')\n")
    out = compose("exec", "-T", "jira-keeper", "python", "-c", code, json.dumps([method, path, token, body]))
    return json.loads(out.stdout)


def tickets():
    path = os.path.join(HERE, "secrets", "tickets.json")
    if os.path.exists(path):
        with open(path) as f:
            return {t["app"]: t["key"] for t in json.load(f)}
    made = []
    for app, (summary, description) in TICKETS.items():
        key = jira("POST", "/issue", "alice-pat", {"fields": {
            "project": {"key": "PLAT"}, "issuetype": {"name": "Task"}, "summary": summary, "description": description}})["key"]
        for move in ("11", "21"):  # To Do -> In Progress -> In Review
            jira("POST", "/issue/%s/transitions" % key, "alice-pat", {"transition": {"id": move}})
        made.append({"app": app, "key": key, "summary": summary, "description": description})
    with open(path, "w") as f:
        json.dump(made, f, indent=1)
    return {t["app"]: t["key"] for t in made}


def main():
    wait_up()
    who = {n: login(n, passwords()[n]) for n in FAKE_TOKENS}
    tok = {n: v[0] for n, v in who.items()}
    ids = {n: v[1]["id"] for n, v in who.items()}
    team = api("GET", "/api/v4/teams/name/platform", tok["jared"])["id"]
    channel = api("GET", "/api/v4/teams/%s/channels/name/upgrades" % team, tok["jared"])["id"]
    t = "%s/teams/%s" % (API, team)

    for name, pat in FAKE_TOKENS.items():
        api("PUT", API + "/me/jira", tok[name], {"token": pat})

    flow = api("GET", t + "/board", tok["jared"])["flow"]
    want = {
        "approvedStatuses": ["Approved", "In Review"], "ticketRole": "Overall lead", "approvedRole": "Overall lead",
        "channelId": channel,
        "roles": [{"name": "Overall lead", "userIds": [ids["alice"], ids["jared"]]},
                  {"name": "Lab manager", "userIds": [ids["bob"]]},
                  {"name": "Kubernetes lead", "userIds": [ids["carol"]]}],
        "stages": [{"id": "dev", "name": "dev", "environments": ["dev1", "dev2"], "pauseName": "PAUSE",
                    "pauseRole": "Lab manager", "upgradeRole": "Kubernetes lead", "signoffs": []},
                   {"id": "prod", "name": "prod", "environments": [], "pauseName": "PAUSE",
                    "pauseRole": "Overall lead", "upgradeRole": "Kubernetes lead", "signoffs": []}],
    }
    if any(flow.get(k) != v for k, v in want.items()):
        api("PUT", t + "/flow", tok["jared"], dict(want, version=flow["version"]))

    keys = tickets()
    have = set()
    for ended in ("", "?ended=true"):
        have |= {u["app"] for u in api("GET", t + "/board" + ended, tok["jared"])["upgrades"]}

    def event(uid, user, **body):
        api("POST", "%s/upgrades/%s/events" % (API, uid), tok[user], body)

    def start(app, old, path, ticket):
        return api("POST", t + "/upgrades", tok["alice"], {"app": app, "fromVersion": old, "versions": path, "ticket": ticket})["id"]

    if not have:  # first run only: what dev1 and dev2 run now
        api("PUT", t + "/running", tok["jared"], {"items": [
            {"environment": "dev1", "app": "GitLab", "version": "18.2.0"},
            {"environment": "dev2", "app": "GitLab", "version": "17.11.4"},
            {"environment": "dev1", "app": "Vault", "version": "1.19.5"},
            {"environment": "dev2", "app": "Vault", "version": "1.19.5"},
            {"environment": "dev1", "app": "Kubernetes", "version": "1.32.9"},
            {"environment": "dev2", "app": "Kubernetes", "version": "1.32.9"}]})

    if "GitLab" not in have:  # waits for Carol: dev1 is on 18.2.0, dev2 is not yet
        u = start("GitLab", "17.11.4", ["18.2.0", "18.5.0"], keys["GitLab"])
        event(u, "bob", action="done", step="pause:dev", to=stamp(days=5))
    if "Vault" not in have:  # waits at the dev pause: the step to try "mark it" on
        start("Vault", "1.19.5", ["2.0.0"], keys["Vault"])
    if "Kubernetes" not in have:
        u = start("Kubernetes", "1.32.9", ["1.33.5", "1.34.1"], "PLAT-1")
        event(u, "alice", action="done", step="approved")
        event(u, "bob", action="done", step="pause:dev", to=stamp(days=9))
        event(u, "carol", action="blocked", step="upgraded:dev:1.33.5", text="the demo on Thursday")

    pauses = {p["text"] for p in api("GET", t + "/board", tok["jared"])["pauses"]}
    for user, body in (
        ("alice", {"stageId": "prod", "text": "Year-end freeze: no changes to prod", "to": stamp(days=6)}),
        ("bob", {"stageId": "dev", "text": "Lab power maintenance", "from": stamp(days=3), "to": stamp(days=3, hours=4)}),
    ):
        if body["text"] not in pauses:
            api("POST", t + "/pauses", tok[user], body)

    for u in api("GET", t + "/board", tok["jared"])["upgrades"]:
        step = next((s for s in u["steps"] if s["id"] == u["currentId"]), None)
        print("%s %s: %s%s" % (u["app"], u["versions"][-1], step["label"] if step else "no step left",
                               " (waiting: %s)" % u["blocked"]["text"] if u["blocked"] else ""))


if __name__ == "__main__":
    main()
