"""Two people chat inside Grafana in real browsers. Usage: chat.py <grafana address> <admin password file> <folder for pictures>"""
import hashlib, os, re, sys, time
from playwright.sync_api import sync_playwright
from people import BASE, CHAT, PW, call

OUT = sys.argv[3]
os.makedirs(OUT, exist_ok=True)
bad = 0


def ok(what, good, more=""):
    global bad
    bad += not good
    print("ok  " if good else "FAIL", what, more, flush=True)


team = next(t for t in call("admin", "GET", CHAT + "/bootstrap")[1]["teams"] if t["slug"] == "platform")
channel = next(c for c in call("alice", "GET", CHAT + "/bootstrap")[1]["channels"] if c.get("name") == "deploys")["id"]

with sync_playwright() as pw:
    # Use https or localhost: browsers keep some functions, such as crypto.randomUUID, from other pages.
    browser = pw.chromium.launch()
    import atexit
    atexit.register(lambda: print('     browser errors:', sorted(set(errors))[:8]) if errors else None)
    errors = []

    def person(name):
        c = browser.new_context(viewport={"width": 1500, "height": 900}, base_url=BASE, ignore_https_errors=True)
        ok(f"{name} signs in to Grafana", c.request.post("/login", data={"user": name, "password": PW}).ok)
        p = c.new_page()
        p.on("pageerror", lambda e: errors.append(f"{name}: {e}"))
        p.on("console", lambda m: errors.append(f"{name}: {m.text[:200]}") if m.type == "error" else None)
        return c, p

    def frame(p):
        p.wait_for_selector("iframe[title=Chat]", timeout=30000)
        f = p.frame_locator("iframe[title=Chat]")
        f.locator(".side").first.wait_for(timeout=30000)
        return f

    def box(f):
        return f.locator(".composer textarea, .composer [contenteditable=true], textarea").last

    (ca, alice), (cb, bob) = person("alice"), person("bob")
    t = time.time()
    alice.goto(f"/a/idaten-idaten-app/chat/c/{channel}")
    fa = frame(alice)
    print(f"     opened in {time.time() - t:.2f} s, Grafana included")
    bob.goto(f"/a/idaten-idaten-app/chat/c/{channel}")
    fb = frame(bob)
    box(fa).wait_for()
    box(fb).wait_for()
    alice.wait_for_timeout(1500)
    alice.screenshot(path=f"{OUT}/1-alice.png")

    times = []
    for i in range(12):
        text = f"Rolling out step {i} at {time.time():.3f}"
        box(fb).fill(text)
        t = time.time()
        box(fb).press("Enter")
        fa.get_by_text(text).first.wait_for(timeout=15000)
        times.append((time.time() - t) * 1000)
        alice.wait_for_timeout(120)
    times.sort()
    ok("Bob's messages reach Alice", True, f"typical {times[6]:.0f} ms, slowest {times[-1]:.0f} ms, from pressing Enter to being on Alice's screen")

    alice.wait_for_timeout(3500)  # the hint goes out at most every three seconds
    box(fb).type("I am typing", delay=60)
    try:
        fa.locator(".typing", has_text="Bob Tester is typing").first.wait_for(timeout=5000)
        ok("Alice sees that Bob is typing", True)
    except Exception:
        ok("Alice sees that Bob is typing", False)
    box(fb).fill("")

    for mb in (1, 8):
        data = os.urandom(mb << 20)
        t = time.time()
        r = cb.request.post(f"{CHAT}/files?channelId={channel}", multipart={"file": {"name": f"f{mb}.bin", "mimeType": "application/octet-stream", "buffer": data}}, headers={"Origin": BASE}, timeout=120000)
        up = time.time() - t
        if not r.ok:
            ok(f"file of {mb} MB", False, f"{r.status} {r.text()[:160]}")
            continue
        t = time.time()
        g = ca.request.get(f"{CHAT}/files/{r.json()['id']}", timeout=120000) if cb.request.post(f"{CHAT}/channels/{channel}/messages", data={"body": "a file", "fileIds": [r.json()["id"]]}, headers={"Origin": BASE}).ok else None
        ok(f"file of {mb} MB", bool(g and g.ok and hashlib.sha256(g.body()).digest() == hashlib.sha256(data).digest()), f"up {up:.1f} s, down {time.time() - t:.1f} s")

    r = cb.request.post(f"{CHAT}/files?channelId={channel}", multipart={"file": {"name": "big.bin", "mimeType": "application/octet-stream", "buffer": os.urandom(12 << 20)}}, headers={"Origin": BASE}, timeout=120000)
    ok("a file of 12 MB is refused", not r.ok, str(r.status))

    # Addresses
    fa.locator("a.side-row").first.click()
    alice.wait_for_timeout(700)
    ok("the address bar follows", "/a/idaten-idaten-app/chat/" in alice.url and channel not in alice.url, alice.url)
    alice.evaluate("history.back()")
    alice.wait_for_timeout(900)
    ok("the Back button stays inside chat", channel in alice.url, alice.url)
    ok("and shows that channel", fa.get_by_text("Rolling out step 11").first.is_visible())
    alice.evaluate("history.forward()")
    alice.wait_for_timeout(700)
    ok("Forward works too", channel not in alice.url, alice.url)
    alice.evaluate("history.back()")
    alice.wait_for_timeout(700)
    alice.reload()
    fa = frame(alice)
    fa.get_by_text("Rolling out step 11").first.wait_for(timeout=20000)
    ok("a reload opens the same channel", channel in alice.url)

    # Leaving to another Grafana page and coming back
    alice.goto("/dashboards")
    alice.wait_for_timeout(800)
    alice.goto(f"/a/idaten-idaten-app/chat/c/{channel}")
    fa = frame(alice)
    box(fa).wait_for()

    # Who may do what
    anon = browser.new_context(base_url=BASE, ignore_https_errors=True)
    r = anon.request.get(CHAT + "/me")
    ok("without a Grafana sign-in there is nothing", r.status == 401, str(r.status))
    for path in ("/auth/local", "/auth/logout", "/%61uth/local", "/../v1/auth/local"):
        r = ca.request.post(CHAT + path, data={"username": "x", "password": "y"}, headers={"Origin": BASE})
        ok(f"closed route {path}", r.status in (400, 404), str(r.status))
    r = ca.request.get(CHAT + "/me", headers={"X-Grafana-User": "admin", "X-Grafana-Id": "admin", "X-WEBAUTH-USER": "admin", "Authorization": "Bearer mst_x"})
    ok("made-up user headers change nothing", r.status == 401 or r.ok and r.json()["username"] == "alice", f"{r.status} {r.json().get('username')}")
    ca.add_cookies([{"name": "__Host-idaten_session", "value": "made-up", "url": BASE, "secure": True}])
    r = ca.request.get(CHAT + "/me")
    ok("nor does a made-up session cookie", r.ok and r.json()["username"] == "alice", str(r.status))
    r = ca.request.post(f"{CHAT}/channels/{channel}/messages", data={"body": "from another site"}, headers={"Origin": "https://evil.example", "Sec-Fetch-Site": "cross-site"})
    ok("a request from another site is refused", r.status == 403, str(r.status))
    r = ca.request.get(CHAT + "/admin/settings")
    ok("a Viewer is not a chat admin", r.status in (403, 404), str(r.status))

    alice.screenshot(path=f"{OUT}/2-alice.png")
    if os.environ.get("RESTART"):
        import subprocess
        fb.get_by_text("Rolling out step 11").first.wait_for()
        subprocess.run(os.environ["RESTART"], shell=True, check=True)
        t = time.time()
        text = f"After the restart {time.time():.0f}"
        while True:
            s, _ = call("bob", "POST", f"{CHAT}/channels/{channel}/messages", {"body": text}) if True else (0, 0)
            if s < 300 or time.time() - t > 60:
                break
            time.sleep(0.5)
        fa.get_by_text(text).first.wait_for(timeout=60000)
        ok("after a restart Alice's open page catches up by itself", True, f"{time.time() - t:.1f} s")
    seen = sorted({re.sub(r"\d{2,}", "N", e) for e in errors})
    print("     browser errors:", len(errors), seen[:6])
    browser.close()
print("ALL GOOD" if not bad else f"{bad} FAILED")
