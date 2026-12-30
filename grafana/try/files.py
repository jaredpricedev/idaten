"""Large files through Grafana, timed with a plain client. Usage: files.py <grafana address> <admin password file> [size in MB ...]"""
import base64, hashlib, http.client, json, os, sys, time, urllib.parse
from people import BASE, CHAT, LAB, PW, call

u = urllib.parse.urlsplit(BASE)
auth = {"Authorization": "Basic " + base64.b64encode(f"bob:{PW}".encode()).decode()}
channel = next(c for c in call("bob", "GET", CHAT + "/bootstrap")[1]["channels"] if c.get("name") == "deploys")["id"]


def ask(method, path, body=None, head={}):
    c = http.client.HTTPSConnection(u.hostname, u.port, context=LAB, timeout=120) if u.scheme == "https" else http.client.HTTPConnection(u.hostname, u.port, timeout=120)
    c.request(method, path, body, {**auth, **head})
    r = c.getresponse()
    return r.status, r.read()


for mb in [int(x) for x in sys.argv[3:]] or [1, 10, 40, 95]:
    data = os.urandom(mb << 20)
    b = "x" + os.urandom(12).hex()
    body = (f'--{b}\r\nContent-Disposition: form-data; name="file"; filename="f{mb}.bin"\r\nContent-Type: application/octet-stream\r\n\r\n').encode() + data + f"\r\n--{b}--\r\n".encode()
    t = time.time()
    s, out = ask("POST", f"{CHAT}/files?channelId={channel}", body, {"Content-Type": "multipart/form-data; boundary=" + b})
    up = time.time() - t
    if s >= 300:
        print(f"{mb} MB: refused, {s} {out[:140]}")
        continue
    t = time.time()
    s, got = ask("GET", f"{CHAT}/files/{json.loads(out)['id']}")
    print(f"{mb} MB: up {up:.2f} s, down {time.time() - t:.2f} s, {'same' if hashlib.sha256(got).digest() == hashlib.sha256(data).digest() else 'DAMAGED'}", flush=True)
