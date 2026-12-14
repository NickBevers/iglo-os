# Records the GET answers of the manager on the dev mock into
# web/src/demo/fixtures.json, for the demo build. Run it with the manager on
# 127.0.0.1:8080 and the current login code:
#
#   go run ./dev/mock code | python3 -I dev/demo/record.py
#
# Install Video on the mock before recording its catalogue. Use --video-only
# to update the catalogue and its viewer and library references in an existing recording.
#
# The usage charts are left out. The demo makes those up, because their points
# are most of the data.
import argparse
import base64
import datetime
import http.cookiejar
import json
import re
import sys
import urllib.parse
import urllib.request

BASE = "http://127.0.0.1:8080/api"
OUT = "web/src/demo/fixtures.json"

parser = argparse.ArgumentParser(description="Record the dev mock for the demo build.")
parser.add_argument("--video-only", action="store_true", help="Update the Video catalogue fixtures only.")
parser.add_argument("code", nargs="?", help=argparse.SUPPRESS)
args = parser.parse_args()
code = args.code or sys.stdin.readline().strip()

opener = urllib.request.build_opener(urllib.request.HTTPCookieProcessor(http.cookiejar.CookieJar()))
login = urllib.request.Request(
    BASE + "/auth/login",
    data=json.dumps({"username": "admin", "password": "iglo-dev-password", "code": code}).encode(),
    headers={"Content-Type": "application/json", "X-Iglo-Request": "1"},
)
opener.open(login).read()

answers = {}


def get(path):
    try:
        with opener.open(BASE + path) as response:
            answers[path] = json.loads(response.read())
            return answers[path]
    except urllib.error.HTTPError:
        return None


def video_path(path, viewer, **params):
    if viewer:
        params["viewer_id"] = viewer
    query = urllib.parse.urlencode(params)
    return "/video/catalogue/" + path + ("?" + query if query else "")


def video_pages(path, viewer, **params):
    while page := get(video_path(path, viewer, **params)):
        yield from page["items"]
        if not page["next_cursor"]:
            break
        params["cursor"] = page["next_cursor"]


def record_video():
    viewers = get("/video/viewers")
    if viewers is None:
        return
    # These responses share the catalogue's viewer and library IDs.
    for path in ["/video/status", "/video/devices", "/video/pairings", "/video/import"]:
        get(path)
    for viewer in [""] + [item["id"] for item in viewers.get("items") or []]:
        libraries = get(video_path("libraries", viewer))
        if libraries is None:
            continue
        pending = {}
        for lib in libraries["items"]:
            name = "libraries/" + lib["id"]
            for sort in ["title_asc", "title_desc", "added_desc"]:
                pending.update((item["id"], item) for item in video_pages(name + "/browse", viewer, sort=sort))
            list(video_pages(name + "/recently-added", viewer))
        list(video_pages("search", viewer, q="Kite Observatory"))
        while pending:
            item_id, item = pending.popitem()
            get(video_path("items/" + item_id, viewer))
            if item["kind"] == "series":
                seasons = video_pages("series/" + item_id + "/seasons", viewer)
                pending.update((season["id"], season) for season in seasons)
            if item["kind"] == "season":
                episodes = video_pages("seasons/" + item_id + "/episodes", viewer)
                pending.update((episode["id"], episode) for episode in episodes)
            for art in item["artwork"]:
                if art["kind"] != "primary":
                    continue
                for width in [160, 320]:
                    path = "items/" + item_id + "/artwork/primary"
                    key = video_path(path, "", width=width, rev=art["revision"])
                    if key not in answers:
                        try:
                            with opener.open(BASE + video_path(path, viewer, width=width, rev=art["revision"])) as response:
                                data = base64.b64encode(response.read()).decode("ascii")
                                answers[key] = "data:image/jpeg;base64," + data
                        except urllib.error.HTTPError:
                            pass


if not args.video_only:
    for path in ["/auth/me", "/overview", "/apps", "/logs/tasks", "/updates", "/inbox", "/music/jobs", "/gaming",
                 "/gaming/pairing", "/gaming/games", "/storage/bindings", "/setup", "/workloads", "/jellyfin",
                 "/self-update", "/backups", "/tailscale", "/health", "/apps/fdroid/repository"]:
        get(path)
    for vmid in [0] + [guest["vmid"] for guest in answers["/overview"]["guests"]]:
        for priority in range(8):
            get(f"/logs/journal?vmid={vmid}&priority={priority}&lines=500")
        if vmid:
            get(f"/logs/docker?vmid={vmid}&lines=200")
    for task in answers["/logs/tasks"]:
        get(f"/logs/tasks/{task['node']}/log?" + urllib.parse.urlencode({"upid": task["upid"]}))
    for app in answers["/apps"]["apps"]:
        get(f"/apps/{app['id']}/vpn")
        get(f"/apps/{app['id']}/update")


record_video()
recorded = datetime.datetime.now(datetime.timezone.utc).isoformat(timespec="seconds").replace("+00:00", "Z")
if args.video_only:
    if "/video/catalogue/libraries" not in answers:
        raise SystemExit("Install Video on the dev mock before recording the catalogue.")
    with open(OUT) as file:
        existing = json.load(file)
    shift = datetime.datetime.fromisoformat(existing["recordedAt"]) - datetime.datetime.fromisoformat(recorded)

    def rebase_time(match):
        date = datetime.datetime.fromisoformat(match[1]) + shift
        return '"' + date.isoformat().replace("+00:00", "Z") + '"'

    # Keep other fixtures on their original recording clock.
    rebased = re.sub(r'"(\d{4}-\d{2}-\d{2}T\d{2}:\d{2}:\d{2}(?:\.\d+)?Z)"', rebase_time, json.dumps(answers))
    answers = {
        key: value for key, value in existing["answers"].items()
        if key not in answers and not key.startswith("/video/catalogue/")
    } | json.loads(rebased)
    recorded = existing["recordedAt"]

with open(OUT, "w") as file:
    json.dump({"recordedAt": recorded, "answers": answers}, file, indent=1, sort_keys=True)
    file.write("\n")
print(len(answers), "answers in", OUT)
