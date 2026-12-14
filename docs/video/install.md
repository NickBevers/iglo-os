# Install Video

Video is optional. It runs in its own unprivileged Debian LXC named `video`.
Jellyfin stays as it is. Updating Iglo-OS or the media stack leaves Video
alone. It also leaves Jellyfin in place.

## Install

1. In Storage, connect the Videos share used by the media stack. The share
   can be read-only or writable on the host. Video's guest always mounts it
   read-only at `/data/media`.
2. From Apps, choose Video, the guest disk storage and the Videos binding.
   Enter the existing Movies and Series folder names. Enter Anime and Anime
   movies if they have their own folders. Blank anime choices use Series and
   Movies. Video indexes each shared folder once. Create any missing folders
   before installing. Empty folders are fine.
3. Enter an unused private IPv4 address with its prefix, such as
   `192.168.1.220/24`, and the gateway on that subnet. Use the same subnet and
   prefix as the Proxmox bridge `vmbr0`. Choose an address outside the DHCP
   pool and different from the manager's address.
4. Wait for the Apps operation to finish. If it fails, check its log, fix
   the share or the manager connection and retry with the saved answers.

Open **Apps > Video** to check scans, manage viewers and pair or revoke devices.

The backend install is available through the Apps API. Send
`POST /api/apps/video/install` with a manager session and
`X-Iglo-Request: 1`. Here is an example body.

```json
{
  "video": {
    "storage": "local-lvm",
    "address": "192.168.1.220/24",
    "gateway": "192.168.1.1",
    "videosBinding": "videos",
    "moviesFolder": "movies",
    "seriesFolder": "series",
    "animeFolder": "",
    "animeMoviesFolder": ""
  }
}
```

The installer gives Video 2 cores, 1024 MiB RAM, zero swap and an 8 GiB
guest disk. The Apps check counts the caps of existing guests and keeps
4 GiB for the host. The full guided setup, including Gaming's cap, uses
24,576 MiB for apps. With Video, the 512 MiB manager and the host headroom,
the total is 30,208 MiB of the 32 GiB host limit. Video runs as its own user
under `iglo-video.service`. Debian's `ffmpeg` package provides `ffprobe`.

The manager signs a 90-day certificate for `video.iglo.local`, or the
`video` name under your manager hostname, and the static IPv4 address
chosen at install. The installer records that address in the Proxmox
container description. Before signing or renewing the leaf, the manager
checks that Proxmox reports the same address and prefix on the guest's
`eth0` interface. Apps > Video shows a certificate error if they differ.
The manager renews the leaf with 30 days left and the guest reloads it
while running. The device API uses
HTTPS on 8791 and accepts private LAN addresses. The control API uses 8792
and accepts only the manager's IPv4 address. The guest's nftables service
loads the rules at boot.

The CA private key stays with the manager. The host seals the guest's TLS,
control and webhook credentials with `systemd-creds`, using TPM2 when present.
The webhook token grants permission to queue a rescan. Video reads it from
a private file in RAM.
The guest reads the control credential from a 0600 file in RAM. The agent
reads it over the private socket for the manager. The manager keeps
passwords, keys and tokens out of its browser, logs and Git. The installer reads and deletes the
0600 answer file. The retry file carries the network, storage and folder choices.
Video credentials travel on stdin. Video keeps them off its disk and out
of its backups. The Arr copy of the webhook token follows Arr settings
and backups.
Live events carry only the topic name.

For a Pi, use the guest IP, port 8791 and the manager's root CA. The Pi
verifies the CA and the service name before pairing. See
[Transport and access](api-v1.md#transport-and-access).

## Browse the Video library

Sign in to the manager and open **Video library** under **Media**, or
choose **Browse library** on the Video app page. Choose a library to see
its posters, or search across the libraries you can see. Open a title for
its overview and any available year, runtime and genres. Series details
show their seasons and episodes. This page is for browsing.

The first viewer is selected initially. The manager remembers your choice
in this browser. Choose **No watch status** to see all configured libraries.
With a viewer selected, the page uses their library grants and shows
progress from the TV for films and episodes.

The page refreshes on navigation and on the existing Video live event.
TV progress can change between events. Each visible tab adds up to two
requests per minute to the manager and Video, one for the libraries and
one for the first page of the active library or search. After you load
more pages, that refresh updates watch status on the first page and keeps
your place in the list. Hidden tabs add zero polls. Artwork uses resized
JPEGs from Video through the signed-in manager session.

## Update and roll back

Upgrade Iglo-OS to stage the new Video binary. Then update Video from
Apps. The update refreshes the Debian dependencies, binary and unit and
checks the HTTPS health endpoint. It keeps `/var/lib/iglo-video` and the
control credential. The guest needs its Videos binding mounted for updates.

If the guest storage supports snapshots, Apps takes an Iglo snapshot before
the update and tries to roll it back if the update fails. Without snapshot
support, restore a known good guest backup. A snapshot or restore reverts
the guest's local catalogue, settings, pairings and progress. Files on the
NAS stay as they are.

## Back up and remove

The `iglo-backup` job includes the Video guest disk by default. It excludes
both the Videos bind and the host's runtime secrets bind. Keep a separate
backup of the NAS and an encrypted manager data backup with the CA. A
boot-only restore test does not check the share or playback.

For a restore on the same host, keep the static address and the
`iglo-video-address` entry in the Proxmox container description. Use the
original guest ID so the host can unseal its saved credentials if they
are still present. For recovery on another host, restore the
manager CA, reconnect the Videos share with the same binding ID and recreate
the guest's mount dependencies and sealed credentials before starting it.
The manager can then issue a new leaf. The restored Video database keeps
the device grants and viewing progress.

Use **Remove** on the Video app and confirm its name. This removes its guest
disk, snapshots, host mount dependencies and sealed credentials.
Existing backups and NAS files survive. Jellyfin and the other media apps
keep running.

## Use Video alongside Jellyfin

Sonarr and Radarr still download and import to the same writable Videos
share through the media stack. Their existing Jellyfin Connect notifications
still drive Jellyfin library updates. Video reads the common files and picks
up imports in its periodic reconcile, every 15 minutes by default.
Use a manual rescan to pick up changes sooner.

### Import notifications

After a Video install, Iglo-OS connects Sonarr and Radarr if the media stack
exists. A failed connection leaves Video installed. For an existing Video
guest, update both Video and the media stack in Apps. Then open **Video >
Sonarr and Radarr** and choose **Connect Sonarr and Radarr** once. Automatic
connection runs only on a fresh install. The Video page shows the current
connection status and lets you disconnect. Each app has a separate Connect
entry called **Iglo Video** for imports, upgrades, renames and deletes.

Choosing **Connect Sonarr and Radarr** also enables the **Kodi (XBMC) /
Emby** metadata provider in both apps. The first enable queues a library
rescan in each app to write artwork and NFO files for existing titles.
Sonarr and Radarr keep images already at the target path. Sonarr can write
`clearlogo.png` when a series logo is available. The apps rewrite
`tvshow.nfo`, `<filename>.nfo` and `movie.nfo` when the generated content
differs from what they last wrote. A first write can replace a hand-made NFO.
See [artwork and NFO files](metadata.md#artwork-tracks-and-duration) for
naming and overwrite details.
[Sonarr NFO and image writes](https://github.com/Sonarr/Sonarr/blob/v4.0.20.3014/src/NzbDrone.Core/Extras/Metadata/MetadataService.cs#L246-L355)
[Radarr NFO and image writes](https://github.com/Radarr/Radarr/blob/v6.4.4.10685/src/NzbDrone.Core/Extras/Metadata/MetadataService.cs#L210-L274)
[Sonarr cover extensions](https://github.com/Sonarr/Sonarr/blob/v4.0.20.3014/src/NzbDrone.Core/MediaCover/MediaCoverService.cs#L221-L230)

A media stack update or automatic notification connection leaves this setting
alone. The card reports the outcome of the last artwork setup seen by the host
agent. After an agent restart, choose Connect again to confirm it. A metadata
setup failure leaves notifications connected. If a rescan failed to queue,
choosing Connect again retries it for the affected app.

Disconnect closes the webhook port and removes both notification entries.
The metadata providers stay enabled and Jellyfin can also use their
[sidecar files](metadata.md#artwork-tracks-and-duration). Removing Video
also asks the media stack to remove its notification entries. If you replace
the media stack, connect it again even if it gets the same container ID.
The periodic reconcile still covers missed changes and new sidecars.

The Video guest binds a dedicated HTTP listener to its static IPv4 address
on port 8793. The guest firewall admits only the media stack guest's current
IPv4 address on that port. The manager rechecks that address every minute.
A missing address closes the port. The pinned LinuxServer images can add a
custom CA through a mounted `/custom-cont-init.d` script. The deployed media
stack does not have that mount. Persisting manager CA trust would require
changing and recreating both Arr containers. This connection uses the
source restricted HTTP listener. The header travels unencrypted on that
local connection. The device and manager APIs keep HTTPS.
Checked Sonarr image revision `c050966` and Radarr image revision `8cdb718`
on 2026-12-12.
[LinuxServer startup hooks](https://docs.linuxserver.io/general/container-customization/#custom-scripts)
[Sonarr image source](https://github.com/linuxserver/docker-sonarr/tree/c050966cdd75bc0f8a81d510c3aec0b07c29167f)
[Radarr image source](https://github.com/linuxserver/docker-radarr/tree/8cdb7184f43472588f91096d922ee5cbfab8ea10)

The stock Webhook provider saves the token in its notification database
and displays it in the Arr editor. This is an accepted exception to the
browser rule, like the Jellyfin key in the MediaBrowser connection. The
Arr editor is behind Arr's own login. The token can only queue a rescan,
and Video debounces and rate limits requests. Only the media stack guest
can reach the receiver. The manager browser receives only the connection
status. The installer seals the Video copy on the host. The agent passes
the token into the media guest on stdin. Checked Sonarr v4.0.20.3014 and
Radarr v6.4.4.10685 on 2026-12-12.
[Sonarr header settings](https://github.com/Sonarr/Sonarr/blob/v4.0.20.3014/src/NzbDrone.Core/Notifications/Webhook/WebhookSettings.cs)
[Radarr header settings](https://github.com/Radarr/Radarr/blob/v6.4.4.10685/src/NzbDrone.Core/Notifications/Webhook/WebhookSettings.cs)
[Sonarr field serialization](https://github.com/Sonarr/Sonarr/blob/v4.0.20.3014/src/Sonarr.Http/ClientSchema/SchemaBuilder.cs#L32-L45)
[Radarr field serialization](https://github.com/Radarr/Radarr/blob/v6.4.4.10685/src/Radarr.Http/ClientSchema/SchemaBuilder.cs#L32-L45)
[Arr notification editor](https://github.com/Sonarr/Sonarr/blob/v4.0.20.3014/frontend/src/Components/Form/KeyValueListInput.tsx)

### Keep Seerr working

Seerr keeps using Jellyfin for sign-in, library availability and its
existing integration. Its requests still go to Sonarr and Radarr.
Video hosts its own catalogue, devices and viewer progress.
The manager's [Requests page](../requests.md) sends requests to Sonarr and
Radarr without Jellyfin, so it replaces Seerr for requests. Seerr stays
installed until you remove it.
Use [Import from Jellyfin](import.md) on the Video page to preview and
copy a Jellyfin user's progress to a Video viewer.
Keep Jellyfin for Seerr, the fallback for titles the Pi can't play, and
existing clients during coexistence. To move the TV to Video and back, see
[Move the TV to Video, and back](cutover.md).

The integration inventory records the pinned media stack versions checked
on 2026-12-11. The installer and manager use the Video API from the initial
HTTPS service slice, revision `e6be603`, checked on 2026-12-11.
[Integration inventory](inventory.md#t012-jellyfin-dependencies-of-the-media-stack)
