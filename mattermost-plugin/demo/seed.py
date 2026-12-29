"""Team, people, channels, conversation, and the demo teammate. Safe to run again."""
import os

from mm import HERE, api, login, mmctl, password_for, wait_up

PEOPLE = [  # username, first, last, position, system admin
    ("jared", "Jared", "Price", "", True),
    ("alice", "Alice", "Nguyen", "Overall lead", False),
    ("bob", "Bob", "Reyes", "Lab manager", False),
    ("carol", "Carol", "Osei", "Kubernetes lead", False),
    ("dana", "Dana", "Whitfield", "Demo teammate (AI)", False),
]
CHANNELS = [("upgrades", "Upgrades"), ("platform-help", "Platform help")]
TALK = [
    ("upgrades", "alice", "GitLab is on 17.11.4. We have to stop at 18.2 before we can go to 18.5, so plan on two windows per environment."),
    ("upgrades", "bob", "I can hold the lab for dev this week. I'll set the pause before anyone touches dev1 or dev2."),
    ("upgrades", "carol", "Background migrations need to finish on 18.2 before the next hop. I'll check them on dev1 first."),
    ("upgrades", "alice", "Good. Prod waits until both dev environments have been on 18.5.0 for a few days."),
    ("platform-help", "bob", "Is there a runner drain step we should do before the GitLab restart?"),
    ("platform-help", "carol", "Yes, pause the shared runners first. Otherwise jobs fail half way through."),
]


def main():
    wait_up()
    ids, tokens = {}, {}
    for name, first, last, position, admin in PEOPLE:
        password = password_for(name)
        if mmctl("user", "search", name + "@demo.invalid", check=False).returncode != 0 or name not in mmctl("user", "search", name + "@demo.invalid").stdout:
            args = ["user", "create", "--email", name + "@demo.invalid", "--username", name, "--password", password,
                    "--firstname", first, "--lastname", last, "--email-verified", "--disable-welcome-email"]
            mmctl(*args, *(["--system-admin"] if admin else []))
            print("made user", name)
        tokens[name], me = login(name, password)
        ids[name] = me["id"]
        api("PUT", "/api/v4/users/me/patch", tokens[name], {"position": position, "nickname": ""})
        # No welcome tour, tips or checklist.
        prefs = [("tutorial_step", me["id"], "999"), ("recommended_next_steps", "hide", "true"),
                 ("onboarding_task_list", "onboarding_task_list_show", "false"),
                 ("onboarding_task_list", "onboarding_task_list_open", "false"),
                 ("crt_thread_pane_step", me["id"], "999")]
        api("PUT", "/api/v4/users/me/preferences", tokens[name],
            [{"user_id": me["id"], "category": c, "name": n, "value": v} for c, n, v in prefs])

    if mmctl("team", "search", "platform", check=False).stdout.find("platform") < 0:
        mmctl("team", "create", "--name", "platform", "--display-name", "Platform", "--private")
    mmctl("team", "users", "add", "platform", *[p[0] for p in PEOPLE])
    team = api("GET", "/api/v4/teams/name/platform", tokens["jared"])["id"]

    channels = {}
    for name, display in CHANNELS:
        try:
            channels[name] = api("GET", "/api/v4/teams/%s/channels/name/%s" % (team, name), tokens["jared"])["id"]
        except Exception:
            mmctl("channel", "create", "--team", "platform", "--name", name, "--display-name", display)
            channels[name] = api("GET", "/api/v4/teams/%s/channels/name/%s" % (team, name), tokens["jared"])["id"]
        mmctl("channel", "users", "add", "platform:" + name, *[p[0] for p in PEOPLE])

    for channel, cid in channels.items():
        posts = api("GET", "/api/v4/channels/%s/posts?per_page=100" % cid, tokens["jared"])["posts"]
        said = {p["message"] for p in posts.values()}
        for where, who, text in TALK:
            if where == channel and text not in said:
                api("POST", "/api/v4/posts", tokens[who], {"channel_id": cid, "message": text})

    # Dana's access token, then the first direct message to jared.
    os.makedirs(os.path.join(HERE, "secrets"), mode=0o700, exist_ok=True)
    path = os.path.join(HERE, "secrets", "dana.token")
    if not os.path.exists(path):
        mmctl("roles", "member", "dana", check=False)
        made = api("POST", "/api/v4/users/%s/tokens" % ids["dana"], tokens["jared"], {"description": "demo teammate"})
        with os.fdopen(os.open(path, os.O_WRONLY | os.O_CREAT, 0o600), "w") as f:
            f.write(made["token"])
    dm = api("POST", "/api/v4/channels/direct", tokens["dana"], [ids["dana"], ids["jared"]])["id"]
    posts = api("GET", "/api/v4/channels/%s/posts?per_page=100" % dm, tokens["dana"])["posts"]
    if not any(p["user_id"] == ids["dana"] for p in posts.values()):
        api("POST", "/api/v4/posts", tokens["dana"], {"channel_id": dm, "message":
            "Hi Jared, I'm Dana, the AI demo teammate. I'm a small language model running on this demo machine, "
            "not a person. Ask me about the upgrades. In a direct message or with @dana you can also tell me "
            "\"the Vault pause is set, mark it\" or \"note that Kubernetes is waiting for the lab\"."})
    print("seeded")


if __name__ == "__main__":
    main()
