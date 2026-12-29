"""Upload, configure and enable the plugin, then check that it runs. Usage: install-plugin.sh <tar.gz>"""
import json
import os
import secrets
import sys
import time

from mm import HERE, PLUGIN_ID, api, compose, login, mmctl, passwords, wait_up


def main():
    if len(sys.argv) != 2 or not os.path.isfile(sys.argv[1]):
        raise SystemExit("usage: install-plugin.sh <tar.gz>")
    wait_up()
    compose("cp", os.path.abspath(sys.argv[1]), "mattermost:/tmp/plugin.tar.gz")
    print(mmctl("plugin", "add", "/tmp/plugin.tar.gz", "--force").stdout.strip())

    keyfile = os.path.join(HERE, "secrets", "plugin.key")
    os.makedirs(os.path.dirname(keyfile), mode=0o700, exist_ok=True)
    if not os.path.exists(keyfile):
        with os.fdopen(os.open(keyfile, os.O_WRONLY | os.O_CREAT, 0o600), "w") as f:
            f.write(secrets.token_urlsafe(32))
    with open(keyfile) as f:
        key = f.read().strip()

    token, _ = login("jared", passwords()["jared"])
    api("PUT", "/api/v4/config/patch", token,
        {"PluginSettings": {"Plugins": {PLUGIN_ID: {"jiraurl": "http://fakejira:8190", "encryptionkey": key}}}})
    mmctl("plugin", "disable", PLUGIN_ID, check=False)
    mmctl("plugin", "enable", PLUGIN_ID)

    state = None
    for _ in range(15):
        found = [s for s in api("GET", "/api/v4/plugins/statuses", token) if s["plugin_id"] == PLUGIN_ID]
        state = found[0]["state"] if found else None
        if state == 2:  # running
            print("running:", PLUGIN_ID, found[0].get("version"))
            return
        time.sleep(2)
    print("NOT running, state", state, file=sys.stderr)
    lines = compose("logs", "--no-color", "--tail", "400", "mattermost").stdout.splitlines()
    print("\n".join([x for x in lines if PLUGIN_ID in x or "plugin" in x.lower()][-40:]), file=sys.stderr)
    raise SystemExit(1)


if __name__ == "__main__":
    main()
