"""Small helpers for the seed scripts. Run on the VM from /opt/demo."""
import json
import os
import secrets
import subprocess
import time
import urllib.error
import urllib.request

HERE = os.path.dirname(os.path.abspath(__file__))
BASE = os.environ.get("MM_URL", "http://127.0.0.1:8065")
PLUGIN_ID = "com.jaredpricedev.upgrades"
PASSWORDS = os.path.join(HERE, "passwords.txt")


class ApiError(Exception):
    def __init__(self, status, body):
        super().__init__("HTTP %s: %s" % (status, body[:300]))
        self.status = status


def api(method, path, token=None, body=None):
    headers = {"Content-Type": "application/json"}
    if token:
        headers["Authorization"] = "Bearer " + token
    data = None if body is None else json.dumps(body).encode()
    req = urllib.request.Request(BASE + path, data=data, method=method, headers=headers)
    try:
        with urllib.request.urlopen(req, timeout=30) as res:
            raw = res.read()
            return json.loads(raw) if raw else None
    except urllib.error.HTTPError as e:
        raise ApiError(e.code, e.read().decode(errors="replace")) from None


def login(user, password):
    req = urllib.request.Request(BASE + "/api/v4/users/login", method="POST", headers={"Content-Type": "application/json"},
                                 data=json.dumps({"login_id": user, "password": password}).encode())
    with urllib.request.urlopen(req, timeout=30) as res:
        return res.headers["Token"], json.load(res)


def compose(*args, check=True):
    return subprocess.run(["docker", "compose", *args], cwd=HERE, check=check, capture_output=True, text=True)


def mmctl(*args, check=True):
    return compose("exec", "-T", "mattermost", "/mattermost/bin/mmctl", "--local", *args, check=check)


def wait_up(seconds=45):
    end = time.time() + seconds
    while True:
        try:
            api("GET", "/api/v4/system/ping")
            return
        except Exception:
            if time.time() > end:
                raise SystemExit("Mattermost does not answer on " + BASE)
            time.sleep(2)


def passwords():
    if not os.path.exists(PASSWORDS):
        return {}
    with open(PASSWORDS) as f:
        return dict(line.split() for line in f if line.strip() and not line.startswith("#"))


def password_for(user):
    known = passwords()
    if user not in known:
        known[user] = secrets.token_urlsafe(14) + "-aA1!"
        fd = os.open(PASSWORDS, os.O_WRONLY | os.O_CREAT | os.O_TRUNC, 0o600)
        with os.fdopen(fd, "w") as f:
            f.write("# user password\n" + "".join("%s %s\n" % kv for kv in known.items()))
    return known[user]
