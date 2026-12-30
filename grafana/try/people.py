"""Makes two Grafana users, and a team and a channel for them. Usage: people.py <grafana address> <file with the admin password>"""
import base64, json, ssl, sys, time, urllib.error, urllib.request

BASE, PW = sys.argv[1].rstrip("/"), open(sys.argv[2]).read().strip()
LAB = ssl._create_unverified_context()  # the lab ingress has a certificate nobody signed
CHAT = "/api/plugins/idaten-idaten-app/resources/idaten/api/v1"


def call(who, method, path, body=None):
    req = urllib.request.Request(BASE + path, method=method, data=None if body is None else json.dumps(body).encode(),
                                 headers={"Content-Type": "application/json", "Authorization": "Basic " + base64.b64encode(f"{who}:{PW}".encode()).decode()})
    try:
        with urllib.request.urlopen(req, timeout=30, context=LAB if BASE.startswith('https') else None) as r:
            t = r.read()
            return r.status, json.loads(t) if t else None
    except urllib.error.HTTPError as e:
        return e.code, e.read().decode()[:300]


if __name__ == "__main__":
    print("health", call("admin", "GET", "/api/plugins/idaten-idaten-app/health"))
    for u in ("alice", "bob"):
        print("user", u, call("admin", "POST", "/api/admin/users", {"name": u.title() + " Tester", "login": u, "email": u + "@example.test", "password": PW})[0])
    t = time.time()
    for u in ("admin", "alice", "bob"):
        s, me = call(u, "GET", CHAT + "/me")
        me = me if s == 200 else {"error": me}
        print("me", u, s, {k: me.get(k) for k in ("username", "displayName", "email", "roles", "error")}, f"{time.time() - t:.3f}s")
    s, team = call("admin", "POST", CHAT + "/teams", {"name": "Platform", "slug": "platform", "open": True})
    print("team", s, team if s >= 400 else team["id"])
    if s < 400:
        s, ch = call("admin", "POST", f"{CHAT}/teams/{team['id']}/channels", {"name": "deploys", "kind": "public"})
        print("channel", s)
        for u in ("alice", "bob"):
            print("join", u, call(u, "POST", f"{CHAT}/teams/{team['id']}/join")[0], call(u, "POST", f"{CHAT}/channels/{ch['id']}/join")[0])
