"""A picture with an ordinary conversation. Usage: scene.py <grafana address> <admin password file> <folder>"""
import sys
from playwright.sync_api import sync_playwright
from people import BASE, CHAT, PW, call

team = next(t for t in call("admin", "GET", CHAT + "/bootstrap")[1]["teams"] if t["slug"] == "platform")["id"]
s, ch = call("admin", "POST", f"{CHAT}/teams/{team}/channels", {"name": "platform-help", "kind": "public"})
if s < 300:
    for u in ("alice", "bob"):
        call(u, "POST", f"{CHAT}/channels/{ch['id']}/join")
    for u, t in (("bob", "Mimir in dev1 has not sent samples from the **database** cluster since 10:40. Is somebody on it?"),
                 ("alice", "Looking. The remote write queue is full:"),
                 ("alice", "```\nremote_write: dropping samples, shards at max (50)\n```"),
                 ("bob", "I can raise the shard limit through Flux, or do you want to find the cause first?"),
                 ("alice", "Cause first please. A new rule from this morning writes 40,000 series. I'll take it out."),
                 ("bob", "Samples are coming in again. Thanks!")):
        call(u, "POST", f"{CHAT}/channels/{ch['id']}/messages", {"body": t})
channel = next(c for c in call("alice", "GET", CHAT + "/bootstrap")[1]["channels"] if c.get("name") == "platform-help")["id"]
with sync_playwright() as pw:
    c = pw.chromium.launch().new_context(viewport={"width": 1280, "height": 720}, device_scale_factor=1, base_url=BASE, ignore_https_errors=True)
    c.request.post("/login", data={"user": "alice", "password": PW})
    p = c.new_page()
    p.goto(f"/a/idaten-idaten-app/chat/c/{channel}?theme=dark")
    p.frame_locator("iframe[title=Chat]").get_by_text("Samples are coming in again").wait_for(timeout=30000)
    p.wait_for_timeout(1500)
    p.screenshot(path=f"{sys.argv[3]}/scene.jpg", type="jpeg", quality=60)
print("done")
