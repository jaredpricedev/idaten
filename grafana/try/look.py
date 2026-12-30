"""Small pictures of the page. Usage: look.py <grafana address> <admin password file> <folder>"""
import sys
from playwright.sync_api import sync_playwright
from people import BASE, CHAT, PW, call

channel = next(c for c in call("bob", "GET", CHAT + "/bootstrap")[1]["channels"] if c.get("name") == "deploys")["id"]
with sync_playwright() as pw:
    b = pw.chromium.launch()
    for name, theme in (("dark", "dark"), ("light", "light")):
        c = b.new_context(viewport={"width": 1440, "height": 860}, device_scale_factor=0.7, base_url=BASE, ignore_https_errors=True)
        c.request.post("/login", data={"user": "alice", "password": PW})
        p = c.new_page()
        p.goto(f"/a/idaten-idaten-app/chat/c/{channel}?theme={theme}")
        f = p.frame_locator("iframe[title=Chat]")
        f.locator(".side").first.wait_for(timeout=30000)
        p.wait_for_timeout(2500)
        print(name, "frame", p.locator("iframe[title=Chat]").bounding_box(), "page scrolls", p.evaluate("document.documentElement.scrollHeight > innerHeight"))
        p.screenshot(path=f"{sys.argv[3]}/look-{name}.jpg", type="jpeg", quality=55)
