"""Two Grafana servers, one person on each. Usage: two.py <grafana address> <admin password file> <first server> <second server>
Servers are pod addresses, so that nobody lands on the same one by chance."""
import json, sys, time
from playwright.sync_api import sync_playwright
from people import BASE, CHAT, PW, call

channel = next(c for c in call("bob", "GET", CHAT + "/bootstrap")[1]["channels"] if c.get("name") == "deploys")["id"]
host = BASE.split("//")[1]
with sync_playwright() as pw:
    pages = []
    for name, pod in zip(("alice", "bob"), sys.argv[3:5]):
        # Localhost counts as secure without a certificate, and each browser gets its own server behind that name.
        b = pw.chromium.launch(args=[f"--host-resolver-rules=MAP localhost {pod}"])
        c = b.new_context(ignore_https_errors=True, viewport={"width": 1400, "height": 850})
        p = c.new_page()
        p.goto("http://localhost:3000/login")
        s = p.evaluate("(b) => fetch('/login', {method: 'POST', headers: {'Content-Type': 'application/json'}, body: b}).then((r) => r.status)", json.dumps({"user": name, "password": PW}))
        p.goto(f"http://localhost:3000/a/idaten-idaten-app/chat/c/{channel}")
        f = p.frame_locator("iframe[title=Chat]")
        f.locator(".side").first.wait_for(timeout=30000)
        pages.append((name, p, f))
        print(name, "on", pod, "signed in:", s)
    (_, pa, fa), (_, pb, fb) = pages
    for who, a, b in (("Bob to Alice", fb, fa), ("Alice to Bob", fa, fb)):
        times = []
        for i in range(8):
            text = f"{who} {i} {time.time():.2f}"
            box = a.locator(".composer textarea, .composer [contenteditable=true], textarea").last
            box.fill(text)
            t = time.time()
            box.press("Enter")
            b.get_by_text(text).first.wait_for(timeout=15000)
            times.append((time.time() - t) * 1000)
            time.sleep(0.15)
        times.sort()
        print(f"ok   {who}, across two servers: typical {times[4]:.0f} ms, slowest {times[-1]:.0f} ms")
