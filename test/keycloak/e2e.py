#!/usr/bin/env python3
"""End-to-end sign-in test: a real Idaten server, a real Keycloak, and a scripted browser that submits the real
login form. Needs PostgreSQL (PGHOST, PGPORT, PGUSER, PGPASSWORD) and Java 21. See README.md."""
import base64, html.parser, http.client, json, os, pathlib, re, subprocess, sys, tempfile, time, urllib.parse

HERE = pathlib.Path(__file__).resolve().parent
REPO = HERE.parent.parent
DB = os.environ.get("E2E_DB", "idaten_auth")
IDATEN = "http://localhost:8103"
OPS = "http://localhost:9103"
KC = "http://localhost:8180"
ISSUER = KC + "/realms/idaten"
ADMIN_PW = os.environ.get("KC_BOOTSTRAP_ADMIN_PASSWORD", "admin-dev-only")
passed = 0


def check(cond, what, detail=""):
    global passed
    if not cond:
        raise AssertionError(f"FAILED: {what} {detail}")
    passed += 1
    print("  ok ", what)


class Browser:
    """Keeps cookies per host and follows redirects only when asked."""

    def __init__(self):
        self.jar = {}
        self.set_cookies = []

    def request(self, method, url, body=None, headers=None, form=None):
        u = urllib.parse.urlsplit(url)
        headers = dict(headers or {})
        if form is not None:
            body = urllib.parse.urlencode(form)
            headers["Content-Type"] = "application/x-www-form-urlencoded"
        jar = self.jar.setdefault(u.netloc, {})
        if jar:
            headers["Cookie"] = "; ".join(f"{k}={v}" for k, v in jar.items())
        c = http.client.HTTPConnection(u.netloc, timeout=30)
        c.request(method, (u.path or "/") + ("?" + u.query if u.query else ""), body, headers)
        r = c.getresponse()
        data = r.read().decode(errors="replace")
        for name, value in r.getheaders():
            if name.lower() == "set-cookie":
                self.set_cookies.append(value)
                k, _, v = value.split(";")[0].partition("=")
                if v in ("", '""') or re.search(r"(?i)max-age=0\b", value):
                    jar.pop(k, None)
                else:
                    jar[k] = v
        loc = r.getheader("Location")
        c.close()
        return r.status, urllib.parse.urljoin(url, loc) if loc else None, data

    def api(self, method, path, body=None, headers=None):
        headers = dict(headers or {})
        if body is not None:
            body = json.dumps(body)
            headers["Content-Type"] = "application/json"
        s, _, data = self.request(method, IDATEN + "/api/v1" + path, body, headers)
        return s, (json.loads(data) if data.startswith(("{", "[")) else data)

    def me(self):
        return self.api("GET", "/me")


class LoginForm(html.parser.HTMLParser):
    action = None

    def handle_starttag(self, tag, attrs):
        a = dict(attrs)
        if tag == "form" and a.get("id") == "kc-form-login":
            self.action = a["action"]


def begin(b, user, to="/t/platform"):
    """Runs the flow up to the callback URL Keycloak redirects to, without visiting it."""
    s, authorize, body = b.request("GET", IDATEN + "/api/v1/auth/oidc/start?to=" + urllib.parse.quote(to, safe=""))
    assert s == 302, f"start answered {s}: {body}"
    q = urllib.parse.parse_qs(urllib.parse.urlsplit(authorize).query)
    assert authorize.startswith(ISSUER) and q["code_challenge_method"] == ["S256"] and q["nonce"] and q["state"], authorize
    s, loc, page = b.request("GET", authorize)
    if s == 200:
        form = LoginForm()
        form.feed(page)
        assert form.action, "Keycloak did not show its login form:\n" + page[:2000]
        s, loc, page = b.request("POST", form.action, form={"username": user, "password": "idaten-dev", "credentialId": ""})
    assert s == 302 and loc and loc.startswith(IDATEN + "/api/v1/auth/oidc/callback"), f"login: {s} {loc} {page[:1500]}"
    return loc


def login(user, to="/t/platform"):
    b = Browser()
    cb = begin(b, user, to)
    s, loc, body = b.request("GET", cb)
    assert s == 302, f"callback answered {s}: {body}"
    return b, loc


class Admin:
    """The Keycloak admin REST API."""

    def call(self, method, path, body=None, ok=(200, 201, 204)):
        b = Browser()
        s, _, data = b.request("POST", KC + "/realms/master/protocol/openid-connect/token",
                               form={"grant_type": "password", "client_id": "admin-cli", "username": "admin", "password": ADMIN_PW})
        assert s == 200, data
        headers = {"Authorization": "Bearer " + json.loads(data)["access_token"], "Content-Type": "application/json"}
        s, _, data = b.request(method, KC + "/admin/realms/idaten" + path, None if body is None else json.dumps(body), headers)
        assert s in ok, f"keycloak {method} {path}: {s} {data}"
        return json.loads(data) if data else None

    def user(self, name):
        return self.call("GET", f"/users?exact=true&username={name}")[0]["id"]

    def client(self):
        return self.call("GET", "/clients?clientId=idaten")[0]["id"]

    def role(self, user, name, grant):
        cid = self.client()
        role = self.call("GET", f"/clients/{cid}/roles/{name}")
        self.call("POST" if grant else "DELETE", f"/users/{self.user(user)}/role-mappings/clients/{cid}", [role])

    def group(self, user, path, join):
        gid = self.call("GET", "/group-by-path" + path)["id"]
        self.call("PUT" if join else "DELETE", f"/users/{self.user(user)}/groups/{gid}")


def sql(statement):
    return subprocess.run(["psql", "-d", DB, "-v", "ON_ERROR_STOP=1", "-qAt", "-c", statement], check=True, capture_output=True, text=True).stdout.strip()


class Idaten:
    def __init__(self, binary, workdir, **extra):
        self.env = dict(os.environ, IDATEN_PUBLIC_URL=IDATEN, IDATEN_LISTEN=":8103", IDATEN_OPS_LISTEN=":9103",
                        IDATEN_DATABASE_URL=f"postgres://{os.environ.get('PGUSER', 'idaten')}:{os.environ.get('PGPASSWORD', 'idaten')}@{os.environ.get('PGHOST', '127.0.0.1')}:{os.environ.get('PGPORT', '5432')}/{DB}?sslmode=disable",
                        IDATEN_ENCRYPTION_KEY=base64.b64encode(b"e2e-only-key-not-for-production!").decode(),
                        IDATEN_STORAGE_PATH=str(workdir / "files"), IDATEN_OIDC_ISSUER=ISSUER,
                        IDATEN_OIDC_INTERNAL_URL="http://127.0.0.1:8180/realms/idaten",  # as a pod would reach Keycloak
                        IDATEN_OIDC_CLIENT_SECRET="idaten-dev-secret", IDATEN_OIDC_ATTRIBUTE_CLAIMS="clearance",
                        IDATEN_OIDC_REVALIDATE_EVERY="2s", IDATEN_LOCAL_LOGIN="true")
        self.env.update(extra)
        self.binary, self.log = binary, workdir / "idaten.log"

    def __enter__(self):
        with open(self.log, "a") as out:
            self.p = subprocess.Popen([self.binary, "serve"], env=self.env, stdout=out, stderr=out)
        for _ in range(100):
            assert self.p.poll() is None, "idaten exited:\n" + self.log.read_text()[-3000:]
            try:
                if Browser().request("GET", OPS + "/readyz")[0] == 200:
                    return self
            except OSError:
                pass
            time.sleep(0.1)
        raise AssertionError("idaten never became ready:\n" + self.log.read_text()[-3000:])

    def __exit__(self, *_):
        self.p.terminate()
        self.p.wait(40)


def revalidate(b):
    time.sleep(2.3)
    return b.me()


def run(binary, work):
    kc = Admin()
    subprocess.run(["dropdb", "--if-exists", "--force", DB], check=True)
    subprocess.run(["createdb", DB], check=True)
    server = Idaten(binary, work)
    subprocess.run([binary, "migrate"], env=server.env, check=True, stdout=subprocess.DEVNULL)
    version = subprocess.run([binary, "version"], capture_output=True, text=True).stdout.strip()
    print(version)

    with server:
        print("sign-in and claims")
        alice, landed = login("alice")
        check(landed == IDATEN + "/t/platform", "lands on the requested path", landed)
        cookie = next(c for c in alice.set_cookies if c.startswith("idaten_session="))
        check("HttpOnly" in cookie and "SameSite=Lax" in cookie, "session cookie is HttpOnly and SameSite=Lax", cookie)
        s, me = alice.me()
        check(s == 200 and me["username"] == "alice" and me["email"] == "alice@idaten.test" and me["displayName"] == "Alice Dev" and me["authSource"] == "oidc", "profile comes from the ID token", me)
        check(me["roles"] == ["system_admin"] and me["permissions"] == ["*"], "client role admin gives system_admin", me["roles"])
        check(json.loads(sql("select attributes from users where username='alice'")) == {"clearance": ["secret"]}, "clearance attribute is stored")
        check(sql("select string_agg(external_id, ',' order by external_id) from groups") == "/platform,/platform/sre", "groups arrive with full paths")
        check(sql("select count(*) from sessions where refresh_enc is not null and id_token is not null and oidc_sid is not null") == "1", "refresh token, ID token and sid are kept")

        bob, _ = login("bob")
        check(bob.me()[1]["permissions"] == [], "bob has no permissions")
        carol, _ = login("carol")
        check(carol.me()[1]["isGuest"] is True, "client role guest makes a guest")
        dana, _ = login("dana")
        check(dana.me()[1]["roles"] == ["compliance_officer"], "a client role with an Idaten role's name grants it")

        print("callback protections")
        b = Browser()
        cb = begin(b, "bob")
        saved = json.loads(json.dumps(b.jar))
        s, _, body = Browser().request("GET", cb)
        check(s == 400, "a browser without the binding cookie is refused", s)
        s, _, body = b.request("GET", re.sub(r"state=([^&]+)", r"state=\1x", cb))
        check(s == 400 and "Try again" in body, "tampered state is refused", s)
        s, _, _ = b.request("GET", cb)
        check(s == 302, "the untouched callback still works")
        b.jar = saved
        s, _, body = b.request("GET", cb)
        check(s == 400 and "idaten_session" not in b.jar.get("localhost:8103", {}), "a replayed callback is refused", s)
        _, landed = login("bob", to="//evil.example/x")
        check(landed == IDATEN + "/", "an off-site return address is ignored", landed)

        print("group links and revalidation")
        team, general = "01900000-0000-7000-8000-000000000001", "01900000-0000-7000-8000-000000000002"
        sql(f"insert into teams(id,slug,name) values('{team}','platform','Platform'); insert into channels(id,team_id,kind,slug,name) values('{general}','{team}','public','general','General')")
        sql(f"insert into group_links(id,group_id,kind,target) select '01900000-0000-7000-8000-000000000003',id,'team','{team}' from groups where external_id='/platform/sre'")
        member = f"select count(*) from team_members m join users u on u.id=m.user_id where u.username='alice' and m.team_id='{team}'"
        revalidate(alice)
        check(sql(member) == "1", "a group link puts the group's members in the team")
        check(sql(f"select count(*) from channel_members m join users u on u.id=m.user_id where u.username='alice' and m.channel_id='{general}'") == "1", "and in its general channel")
        kc.group("alice", "/platform/sre", join=False)
        revalidate(alice)
        check(sql(member) == "0", "leaving the Keycloak group removes the membership")
        kc.role("alice", "admin", grant=False)
        s, me = revalidate(alice)
        check(s == 200 and me["permissions"] == [] and me["roles"] == [], "losing the Keycloak admin role removes system_admin", me)
        check(sql("select count(*) from audit_log where action='role.revoke'") == "1", "the role change is audited")
        kc.role("alice", "admin", grant=True)
        kc.group("alice", "/platform/sre", join=True)
        _, me = revalidate(alice)
        check(me["permissions"] == ["*"] and sql(member) == "1", "both come back when restored")

        uid = kc.user("dana")
        rep = kc.call("GET", f"/users/{uid}")
        kc.call("PUT", f"/users/{uid}", dict(rep, enabled=False))
        s, _ = revalidate(dana)
        check(s == 401, "disabling the account in Keycloak ends the session", s)
        check(sql("select count(*) from audit_log where action='session.ended'") == "1", "and is audited")
        kc.call("PUT", f"/users/{uid}", dict(rep, enabled=True))

        print("signing-key rotation")
        realm = kc.call("GET", "")["id"]
        kc.call("POST", "/components", {"name": f"e2e-rotate-{int(time.time())}", "providerId": "rsa-generated", "providerType": "org.keycloak.keys.KeyProvider",
                                        "parentId": realm, "config": {"priority": ["500"], "algorithm": ["RS256"], "keySize": ["2048"]}})
        rotated, _ = login("bob")
        check(rotated.me()[0] == 200, "a new signing key is picked up without a restart")

        print("access tokens")
        s, tok = bob.api("POST", "/me/tokens", {"name": "e2e"})
        check(s == 200 and tok["token"].startswith("mst_"), "personal token created", tok)
        bearer = {"Authorization": "Bearer " + tok["token"]}
        check(Browser().api("GET", "/me", headers=bearer)[0] == 200, "the token works")
        sql("update users set deactivated_at=now() where username='bob'")
        check(Browser().api("GET", "/me", headers=bearer)[0] == 401 and bob.me()[0] == 401, "deactivation stops the token and the session at once")
        nb = Browser()
        cb = begin(nb, "bob")
        s, _, body = nb.request("GET", cb)
        check(s == 403 and "deactivated" in body, "a deactivated person cannot sign in", s)
        sql("update users set deactivated_at=null where username='bob'")

        print("RP-initiated logout")
        s, out = alice.api("POST", "/auth/logout", headers={"Origin": "http://evil.example", "Sec-Fetch-Site": "cross-site"})
        check(s == 403, "cross-site logout request is blocked", s)
        s, out = alice.api("POST", "/auth/logout")
        check(s == 200 and out["redirect"].startswith(ISSUER) and "id_token_hint=" in out["redirect"], "logout returns Keycloak's end-session URL", out)
        check(alice.me()[0] == 401, "the Idaten session is gone")
        s, loc, body = alice.request("GET", out["redirect"])
        check(s == 302 and loc == IDATEN + "/", "Keycloak ends its session and returns to Idaten", f"{s} {loc} {body[:300]}")
        s, authorize, _ = alice.request("GET", IDATEN + "/api/v1/auth/oidc/start")
        s, loc, page = alice.request("GET", authorize)
        check(s == 200 and "kc-form-login" in page, "the next sign-in asks for a password again", s)

        print("local break-glass account")
        r = subprocess.run([binary, "admin", "breakglass", "bg@idaten.test"], input="a long break-glass passphrase\n", env=server.env, capture_output=True, text=True)
        check(r.returncode == 0, "idaten admin creates the account", r.stderr)
        b = Browser()
        s, _ = b.api("POST", "/auth/local", {"username": "breakglass", "password": "a long break-glass passphrase"})
        check(s == 204 and b.me()[1]["permissions"] == ["*"], "it signs in as a system admin", s)
        check(Browser().api("POST", "/auth/local", {"username": "alice", "password": "idaten-dev"})[0] == 401, "a Keycloak account has no local password")

    # A long revalidation interval, so that only the back-channel call can end the session.
    with Idaten(binary, work, IDATEN_OIDC_REVALIDATE_EVERY="1h"):
        print("back-channel logout")
        bob, _ = login("bob")
        laptop, _ = login("bob")
        dana, _ = login("dana")
        s, out = laptop.api("POST", "/auth/logout")
        laptop.request("GET", out["redirect"])
        time.sleep(3)
        check(bob.me()[0] == 200, "signing out on one device leaves the other signed in")
        laptop, _ = login("bob")
        check(bob.me()[0] == 200 and laptop.me()[0] == 200, "two sessions signed in")
        kc.call("POST", f"/users/{kc.user('bob')}/logout")
        for _ in range(100):
            if bob.me()[0] == 401 and laptop.me()[0] == 401:
                break
            time.sleep(0.1)
        check(bob.me()[0] == 401 and laptop.me()[0] == 401, "an admin sign-out in Keycloak ends every Idaten session", f"{bob.me()[0]} {laptop.me()[0]}")
        check(int(sql("select count(*) from audit_log where action='session.backchannel_logout' and outcome='success'")) >= 1, "through the back-channel endpoint")
        check(sql("select count(*) from events where type='session.revoked'") != "0", "session.revoked is published for every pod's sockets")
        check(dana.me()[0] == 200, "other people stay signed in")

    with Idaten(binary, work, IDATEN_OIDC_REQUIRED_GROUPS="/cyber"):
        print("required groups")
        b = Browser()
        cb = begin(b, "bob")
        s, _, body = b.request("GET", cb)
        check(s == 403 and "not in a group" in body, "someone outside the required groups is refused", s)
        dana, _ = login("dana")
        check(dana.me()[0] == 200, "a member is let in")

    with Idaten(binary, work, IDATEN_OIDC_ISSUER="http://localhost:1/realms/idaten", IDATEN_OIDC_INTERNAL_URL=""):
        print("Keycloak down")
        check(Browser().request("GET", OPS + "/readyz")[0] == 200, "the server starts and is ready")
        s, _, body = Browser().request("GET", IDATEN + "/api/v1/auth/oidc/start")
        check(s == 503 and "is not answering" in body, "sign-in shows a clear error page", s)
        check(dana.me()[0] == 200, "people already signed in carry on")

    log = (work / "idaten.log").read_text()
    check(not any(s in log for s in ["idaten-dev-secret", "a long break-glass passphrase", tok["token"]]), "no secret in the server log")


def main():
    with tempfile.TemporaryDirectory() as tmp:
        work = pathlib.Path(tmp)
        binary = os.environ.get("IDATEN_BIN")
        if not binary:
            binary = str(work / "idaten")
            subprocess.run(["go", "build", "-p", "2", "-o", binary, "./cmd/idaten"], cwd=REPO, check=True, env=dict(os.environ, GOFIPS140="v1.0.0"))
        # Always a fresh realm: the test changes it.
        r = subprocess.run([str(HERE / "start.sh"), "-d"], capture_output=True, text=True, env=dict(os.environ, KC_WORK=str(work / "kc"), IDATEN_PUBLIC_URL=IDATEN))
        if r.returncode:
            sys.exit(r.stderr)
        pid = int(r.stdout.strip().splitlines()[-1])
        try:
            run(binary, work)
            print(f"\n{passed} checks passed")
        except BaseException:
            log = work / "idaten.log"
            if log.exists():
                print(log.read_text()[-4000:], file=sys.stderr)
            raise
        finally:
            if os.environ.get("E2E_KC_LOG"):
                pathlib.Path(os.environ["E2E_KC_LOG"]).write_text((work / "kc" / "keycloak.log").read_text())
            os.kill(pid, 15)
            for _ in range(100):
                try:
                    os.kill(pid, 0)
                    os.waitpid(pid, os.WNOHANG)
                except OSError:
                    break
                time.sleep(0.2)


if __name__ == "__main__":
    main()
