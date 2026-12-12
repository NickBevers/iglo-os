# Iglo Video fixture server

From the repository root, run the fixture in a terminal and leave it open.

```bash
fixture_dir=/tmp/iglo-video-fixture
go run ./dev/videofixture -dir "$fixture_dir"
```

The command builds and starts `iglo-video` on loopback. It prints
the device URL, control URL, CA file and control credential file. The
credential file has mode `0600`.
The development certificate covers `video.iglo.local` and `127.0.0.1`.
Stop the fixture with Ctrl+C.

Install `ffmpeg` and `ffprobe` for the media flow. The fixture uses
`libx264` and `libx265` encoders. It has four second H.264 and HEVC clips
with English and French audio and an English SRT. The catalogue has a
film with artwork, a film without artwork, a series with two seasons,
an anime with absolute episode numbers and a file with two episodes.
The extra 90 second film, Long Beacon, lets you test the 60 second
resume floor. Without `ffmpeg`, the command writes the NFOs, artwork and
SRTs and starts the server with an empty catalogue.

## Pair and play over HTTPS

Run these examples in a second Bash terminal with `jq` and `curl`.
Use the same fixture directory. Each bearer header comes from a file
descriptor so it stays out of curl's command line.

```bash
fixture_dir=/tmp/iglo-video-fixture
lan=https://video.iglo.local:8791/api/v1
control=https://video.iglo.local:8792/api/v1/control
ca="$fixture_dir/ca.pem"
origin=${lan%/api/v1}

lan_curl() {
  curl --silent --show-error --fail-with-body --noproxy '*' --cacert "$ca" \
    --resolve video.iglo.local:8791:127.0.0.1 "$@"
}
control_curl() {
  curl --silent --show-error --fail-with-body --noproxy '*' --cacert "$ca" \
    --resolve video.iglo.local:8792:127.0.0.1 \
    --header @<(printf 'Authorization: Bearer %s\n' "$(cat "$fixture_dir/control.credential")") "$@"
}
device_curl() {
  lan_curl --header @<(printf 'Authorization: Bearer %s\n' "$device_token") "$@"
}

lan_curl "$lan/health" | jq
control_curl "$control/status" | jq
```

Wait for status to show `ok`.

```bash
challenge=$(lan_curl "$lan/pairing/start" --json '{"device_label":"Iglo Home TV"}')
printf '%s\n' "$challenge" | jq '{pairing_id, code, expires_at}'
proof=$(printf '%s\n' "$challenge" | jq -c '{pairing_id, pairing_secret}')
control_curl "$control/pairing/pending" | jq
viewers=$(control_curl "$control/viewers")
viewer=$(printf '%s\n' "$viewers" | jq -r '.items[0].id')
approve=$(printf '%s\n' "$challenge" | jq -c --arg viewer "$viewer" \
  '{pairing_id,code,viewer_id:$viewer}')
printf '%s' "$approve" | control_curl "$control/pairing/approve" --json @- | jq
printf '%s' "$proof" | lan_curl "$lan/pairing/poll" --json @- | jq
device=$(printf '%s' "$proof" | lan_curl "$lan/pairing/exchange" --json @-)
device_token=$(printf '%s\n' "$device" | jq -r '.token')
device_id=$(printf '%s\n' "$device" | jq -r '.device_id')
control_curl "$control/devices" | jq
```

Browse Movies and start a play session for Long Beacon.

```bash
libraries=$(device_curl "$lan/libraries")
printf '%s\n' "$libraries" | jq
movies=$(printf '%s\n' "$libraries" | jq -r '.items[] | select(.label=="Movies") | .id')
device_curl "$lan/libraries/$movies/browse?limit=1&sort=title_asc" | jq
item=$(device_curl --get --data-urlencode 'q=Long Beacon' "$lan/search" | jq -r '.items[0].id')
device_curl "$lan/items/$item" | jq
device_curl --head "$lan/items/$item/artwork/primary?width=320"

play=$(device_curl "$lan/items/$item/playback-info" --json '{}')
printf '%s\n' "$play" | jq
session=$(printf '%s\n' "$play" | jq -r '.play_session_id')
stream=$(printf '%s\n' "$play" | jq -r '.stream_url')
subtitle=$(printf '%s\n' "$play" | jq -r '.media.subtitle_tracks[] | select(.source=="external") | .url')
device_curl --dump-header - --output /dev/null --range 0-3 "$origin$stream"
device_curl --dump-header - --output /dev/null --range 1024-2047 "$origin$stream"
device_curl "$origin$subtitle"
```

Send two playback events and check that Continue Watching shows a resume
of 65,000 milliseconds. These positions stand in for player reports.

```bash
event() {
  jq -nc --arg session "$session" --arg type "$1" --argjson seq "$2" --argjson ms "$3" \
    '{play_session_id:$session,event_id:($session+"_"+($seq|tostring)),sequence:$seq,type:$type,position_ms:$ms,paused:false}' |
    device_curl "$lan/items/$item/progress" --json @-
}
event start 1 0 | jq
event progress 2 65000 | jq
device_curl "$lan/continue-watching" | jq
control_curl "$control/rescan" --request POST | jq
device_curl --dump-header - --output /dev/null --range 2048-3071 "$origin$stream"
```

To test persistence, stop the fixture and start its built binary with the
same files. Run this in the fixture terminal.

```bash
"$fixture_dir/iglo-video" \
  -media-root "$fixture_dir/media" -library-config "$fixture_dir/libraries.json" \
  -data-dir "$fixture_dir/data" -listen 127.0.0.1:8791 -control-listen 127.0.0.1:8792 \
  -cert "$fixture_dir/server.pem" -key "$fixture_dir/server-key.pem" \
  -control-credential-file "$fixture_dir/control.credential"
```

In the curl terminal, wait for the fixture to start and read the resume again.
Test revocation with a new stream.

```bash
device_curl "$lan/continue-watching" | jq
play=$(device_curl "$lan/items/$item/playback-info" --json '{}')
stream=$(printf '%s\n' "$play" | jq -r '.stream_url')
device_curl --dump-header - --output /dev/null --range 0-3 "$origin$stream"
control_curl "$control/devices/$device_id" --request DELETE | jq
device_curl --dump-header - --range 4-7 "$origin$stream"
```

The final request returns `401 device_revoked`. Stop the service with
Ctrl+C. For another walkthrough, use a fresh fixture directory.

## Connecting Iglo Home

Use the LAN URL with the fixture CA pinned for local development. Use the
certificate name as TLS SNI and HTTP Host. The curl `--resolve` flag maps
that name to loopback. Pair through the device API and pass the device
bearer header to video and subtitle requests. The manager control port
and its credential belong to the fixture operator. The [API contract](api-v1.md)
specifies the production fingerprint check and the player TLS settings.
