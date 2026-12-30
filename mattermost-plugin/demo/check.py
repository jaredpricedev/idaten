"""Talks to dana as jared by API, times the answers, then deletes the test messages."""
import time

from mm import api, login, passwords, wait_up


def ask(tok, me, dana, channel, text, root=""):
    sent = api("POST", "/api/v4/posts", tok, {"channel_id": channel, "message": text, "root_id": root})
    start = time.time()
    while time.time() - start < 45:
        time.sleep(0.5)
        posts = api("GET", "/api/v4/channels/%s/posts?per_page=20" % channel, tok)["posts"].values()
        for p in posts:
            if p["user_id"] == dana and p["create_at"] > sent["create_at"]:
                print("asked: %s\n  %.1fs: %s" % (text, time.time() - start, p["message"]))
                return sent, p
    print("asked: %s\n  NO ANSWER in 45s" % text)
    return sent, None


def main():
    wait_up()
    print("ping:", api("GET", "/api/v4/system/ping")["status"])
    tok, me = login("jared", passwords()["jared"])
    print("jared signed in, roles:", me["roles"])
    dana = api("GET", "/api/v4/users/username/dana", tok)["id"]
    team = api("GET", "/api/v4/teams/name/platform", tok)["id"]
    dm = api("POST", "/api/v4/channels/direct", tok, [me["id"], dana])["id"]
    helpc = api("GET", "/api/v4/teams/%s/channels/name/platform-help" % team, tok)["id"]
    made = []
    for channel, text in ((dm, "Hey Dana, what do you do on this team?"),
                          (dm, "Are you an AI?"),
                          (dm, "Who has the Vault pause?"),
                          (helpc, "@dana any tips before a GitLab restart?")):
        made += ask(tok, me["id"], dana, channel, text)
    for p in reversed([p for p in made if p]):
        try:
            api("DELETE", "/api/v4/posts/" + p["id"], tok)
        except Exception as e:  # a reply goes away with its thread
            if getattr(e, "status", 0) not in (400, 404):
                raise
    for name, channel in (("direct", dm), ("platform-help", helpc)):
        left = [p for p in api("GET", "/api/v4/channels/%s/posts?per_page=50" % channel, tok)["posts"].values() if not p["type"]]
        print(name, "posts left:", len(left))


if __name__ == "__main__":
    main()
