"""Bob writes once a second while a Grafana server goes away. Does Alice's open page miss anything? Usage: failover.py <address> <admin password file> <seconds>"""
import sys, threading, time
from playwright.sync_api import sync_playwright
from people import BASE, CHAT, PW, call

channel = next(c for c in call("bob", "GET", CHAT + "/bootstrap")[1]["channels"] if c.get("name") == "deploys")["id"]
run, seconds, sent, refused = f"{time.time():.0f}", int(sys.argv[3]), {}, 0


def write():
    global refused
    for i in range(seconds):
        t = time.time()
        try:
            ok = call("bob", "POST", f"{CHAT}/channels/{channel}/messages", {"body": f"beat {run}-{i:03d}"})[0] < 300
        except Exception:
            ok = False
        if ok:
            sent[f"{run}-{i:03d}"] = time.time()
        else:
            refused += 1
        time.sleep(max(0, 1 - (time.time() - t)))


with sync_playwright() as pw:
    c = pw.chromium.launch().new_context(viewport={"width": 1400, "height": 850}, base_url=BASE, ignore_https_errors=True)
    c.request.post("/login", data={"user": "alice", "password": PW})
    p = c.new_page()
    p.goto(f"/a/idaten-idaten-app/chat/c/{channel}")
    f = p.frame_locator("iframe[title=Chat]")
    f.locator(".side").first.wait_for(timeout=30000)
    p.wait_for_timeout(1500)
    w = threading.Thread(target=write)
    w.start()
    print("READY", flush=True)
    seen, end = {}, None
    while end is None or time.time() < end:
        for t in f.get_by_text(f"beat {run}-").all_inner_texts():
            seen.setdefault(t.strip()[5:], time.time())
        p.wait_for_timeout(100)
        if end is None and not w.is_alive():
            end = time.time() + 20
        if end and all(k in seen for k in sent):
            break
    late = sorted((seen[k] - sent[k] for k in sent if k in seen), reverse=True)
    print(f"written {len(sent)}, refused {refused}, on Alice's screen {len([k for k in sent if k in seen])}, longest wait {late[0]:.1f} s, usual {late[len(late) // 2] * 1000:.0f} ms (looked every 100 ms)")
