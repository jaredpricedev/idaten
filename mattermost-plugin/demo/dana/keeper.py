"""The fake Jira forgets on restart. Put the demo's own tickets back, in the same order so they get the same keys."""
import json
import time
import urllib.error
import urllib.request

API = "http://fakejira:8190/rest/api/2"
TOKEN = "alice-pat"  # a seeded test token of the fake, not a secret


def call(method, path, body=None):
    req = urllib.request.Request(API + path, method=method, data=json.dumps(body).encode() if body else None,
                                 headers={"Authorization": "Bearer " + TOKEN, "Content-Type": "application/json"})
    with urllib.request.urlopen(req, timeout=10) as res:
        raw = res.read()
    return json.loads(raw) if raw else None


def missing(key):
    try:
        call("GET", "/issue/" + key)
        return False
    except urllib.error.HTTPError as e:
        if e.code == 404:
            return True
        raise


while True:
    try:
        with open("/secrets/tickets.json") as f:
            wanted = json.load(f)
        for t in wanted:
            if missing(t["key"]):
                made = call("POST", "/issue", {"fields": {
                    "project": {"key": "PLAT"}, "issuetype": {"name": "Task"},
                    "summary": t["summary"], "description": t["description"]}})
                for move in ("11", "21"):  # To Do -> In Progress -> In Review
                    call("POST", "/issue/%s/transitions" % made["key"], {"transition": {"id": move}})
                print("restored", made["key"], flush=True)
    except FileNotFoundError:
        pass
    except Exception as e:  # the fake may still be starting
        print("waiting:", e, flush=True)
    time.sleep(10)
