# Development

You need Go and Node.js 22.

## Run it on your computer

```sh
make dev        # fake Proxmox, fake host agent, API and Vite
make dev-code   # the current login code, in a second terminal
```

Open http://localhost:5173 and log in with `admin` / `iglo-dev-password` and the code from `make dev-code`.

- The fake Proxmox has one node, the manager, Jellyfin, a Docker container and a VM, with disks, storage, backups and tasks.
- Background work can connect to the fake Immich queues at `http://127.0.0.1:18283`, with the sample key `iglo-dev-immich` and node `pve`. This tests the controls, not real Immich performance. The fixture resets its queue state when restarted.
- The fake host agent answers update checks, logs and backup jobs. App installs use the real installer of the agent, and only play the install script: it takes a few seconds. The password `failfailfail12` makes an install fail.
- The fake Proxmox has a Jellyfin container. To try the Jellyfin install, run `touch .dev/no-jellyfin` and reload the Apps page.
- Jellyfin and the media stack use a Videos share from the Storage page, like the other apps. Connect one there first; the fake host only simulates the mount.
- A fake `tailscale` CLI (`dev/bin/tailscale`) logs in 5 seconds after you click Connect.
- The console opens a shell on your own computer, not in a container.
- While the fake gaming container runs, a PC plays on Moonlight. To let a TV join and see the manager stop its session, run `touch .dev/gaming-second-session`.
- The fake host agent sends the same events as the real one, so live updates work in dev mode. It looks for changes once a second, where the real agent relays the events of Wolf and the Music worker as they happen.
- `touch .dev/backup-running` makes the fake Proxmox run a nightly backup, so Background work and the workers hold new heavy work, and the nightly Photos backup waits.
- The fake host has disks for the Photos copy off the NAS: `/mnt/backup-disk` is a disk of its own, `/mnt/second` a partition of the system disk and `/mnt/nas` a share of the NAS. Other folders are on the root disk. Their files, like the marker of the backup disk, are in `.dev/photos-backups/host`. Installing Photos seals a hash of its backup password in `.dev/photos-backups`, never the password. After the first backup, a new install must use the same password, or it stops like the real installer. `touch .dev/backup-disk-unplugged` unplugs the disk, and `touch .dev/fail-photos-backup` makes the next Photos backup fail.
- Everything you change stays in `.dev/`. Delete that folder to start again.
- A fake Jellyfin on `http://127.0.0.1:18096` has a library, two things playing and recent items. The manager is connected to it on the first start. Images are not faked.
- Music, Photos, Video tools and Gaming install like the other apps: the real installer of the agent plays a simulated script. After that, the fake host has their container with sample stats, and their cards show **Sample data**.
- Video is opt-in in the dev mock. Install it through the Apps API with a
  Videos binding. The mock serves a TLS control API with a pending pairing,
  sample devices and viewers. Approving the pairing simulates a TV exchanging
  its challenge. A rescan takes six seconds. Touch
  `.dev/video-share-unavailable` to simulate a missing share, or
  `.dev/video-service-down` to simulate a service outage. Remove the file to
  restore access. The fake Video state resets on mock restart.

## A demo with fake data

`npm run build:demo` in `web/` builds the web app as a static site into `web/dist-demo`. It needs no manager: `web/src/demo` answers the API in the browser with answers recorded from the dev mock. Anything that would change something fails with a message, and the live stream stays closed. A normal build leaves all of it out.

The demo runs on Vercel at https://iglo-os-demo.vercel.app, from `web/vercel.json`. Vercel never builds it: the project is not connected to GitHub, and its root directory is `web`. Deploy from a clean `main`, from the repo root:

```sh
vercel link --yes --project iglo-os-demo --scope nickbevers   # once
make demo
```

`make demo` builds on this machine with `vercel build` and uploads only the result with `vercel deploy --prebuilt --prod`. `web/package.json` asks for Node 22 or newer, so the local build and Vercel agree on the version. The link writes `.vercel/` and `.env.local`, which git ignores.

To record new answers, run the manager on the mock as above, then:

```sh
python3 -I dev/demo/record.py "$(go run ./dev/mock code | tr -dc '0-9' | tail -c 6)"
```

## Against a real Proxmox

The API only reads from Proxmox, except for the actions you click. Use a token with the role from [architecture.md](architecture.md).

```sh
IGLO_DATA_DIR=.data go run ./cmd/iglo admin   # once: create an admin

export PROXMOX_URL=https://<proxmox-ip>:8006
export PROXMOX_TOKEN_ID='iglo@pve!manager'
export PROXMOX_TOKEN_SECRET=<secret>
make dev-api    # terminal 1: API on 127.0.0.1:8080
make dev-web    # terminal 2: Vite, proxies /api to the API
```

Without a host agent, the pages that need it show "the host agent did not answer".

## Tests

```sh
make test       # Go vet and tests, ESLint and the TypeScript check
```

GitHub runs the same checks on every pull request and on main, plus race checks, `gofmt` and Prettier. Build the web app first with `make web`, because the Go tests embed it.

## Test the real install

The installers only run on a Proxmox host. Test them in a nested Proxmox VM on your server:

1. Create a VM with CPU type **host**, 4 cores, 8 GB RAM, a 64 GB disk and the network on `vmbr0`.
2. Install Proxmox VE 9 from its ISO.
3. Build a bundle with `make bundle`, copy it to the VM, and run `./install.sh` as root.

### Bundle the Music library

`make bundle` builds the download worker and library service from the same
[iglo-music](https://github.com/NickBevers/iglo-music) version in `go.mod`.
Iglo-OS supplies both systemd units and the installer in `deploy/stacks/music`.
Release changes in iglo-music first, then update the pin here.

After upgrading Iglo-OS, choose **Update** on the Music app to install both
services in an existing Music container. New installs start both services.
Use HTTPS on port 8792 with the fingerprint below. HTTP on port 8790
sends the token in clear text. Both ports require a bearer token for every
request. The manager talks to the worker on loopback port 8788 through the
agent. Neither calls the library. Checked the token flags, authentication
and upload path in iglo-music `0240380f54b9` on 15 December 2026.

The installer generates 32 random bytes as hex once. The sealed host
credential `/etc/iglo/credentials/host/music_library_token.cred` survives
removal. Updates and reinstalls never replace it. The host unseals the
guest copy at `/run/iglo/secrets/<id>/music_library_token`. The agent reads
it only when an admin chooses [Show under Library token](workers.md#library-token).
The guest sees it at `/mnt/iglo-secrets/music_library_token` as root only.
systemd uses `LoadCredential` to give the library a private file in RAM
at `/run/credentials/iglo-music-library.service/music_library_token`.
The unit passes this path with `-token-file`.

The library serves HTTPS on port 8792 with its own key. The Android app
only uses this port, and the Pi player uses it when it has a fingerprint. To
read the fingerprint, run this in the Music container:

```sh
runuser -u iglo-music -- iglo-music-library -fingerprint -data /var/lib/iglo-music-library
```

The key lives in the service's state folder and survives updates. Every
request needs the library token, and only private networks reach the port.
The token is the real lock: the network limit is a second layer.

## Deploy to your server

`make deploy` puts the tagged commit on your Proxmox host. It runs on your own
machine, and needs SSH access as root to the host (at home, or over
Tailscale).

One time:

1. Install [age](https://github.com/FiloSottile/age) (BSD-3-Clause) with your
   package manager.
2. Make a signing key. The private key goes straight into a file encrypted
   with a passphrase, and never touches the disk unencrypted. Commit the public
   key.

   ```sh
   mkdir -p ~/.config/iglo
   go run ./cmd/iglo-release keygen -public internal/release/signing.pub | age -p -o ~/.config/iglo/signing-key.age
   ```

3. Keep a copy of `signing-key.age` and its passphrase somewhere safe, like
   your password manager. Without them, the agent installs no new version, and
   you install the next one by hand once.

   To keep the key in KeePassXC instead, set `IGLO_SIGNING_KEY_CMD` to a
   command that prints it, like
   `keepassxc-cli show -s -a Password ~/vault.kdbx iglo-signing-key`.

Each time:

```sh
git tag -a v0.2.0 -m v0.2.0
make deploy HOST=root@192.168.1.10
git push origin v0.2.0
```

`make deploy`:

1. Refuses changes that aren't committed, and a commit without a version tag.
2. Runs every check of [AGENTS.md](../AGENTS.md): `make web`, `make test`,
   the race tests, `gofmt`, Prettier, `bash -n` and ShellCheck.
3. Builds the bundle and signs it with your key, which only that one command
   sees.
4. Copies the bundle to `/root/iglo-deploy` on the host. Then
   `iglo-agent upgrade` hands it to the agent over its root-only socket,
   `/run/iglo-agent/admin.sock`, and prints the install log. The agent checks
   the signature and that the version is newer, and rolls back when the new
   version doesn't work. No container can reach that socket.

On a host without Iglo-OS, the same command runs the first install, which
asks for the admin account. The bundle comes from your own machine over SSH,
so it needs no download from anywhere.

## New app image versions

The app stacks pin every image to a digest, and a new Iglo-OS version brings
the new pins. To move an app to its newest images, run
`go run ./dev/pinimages deploy/stacks/arr/compose.yaml`. It pins each tag to
the digest it points to now, with the version from the image's label. Test
the stack with them on a server before you deploy; `dev/pinimages` refuses
nothing, the test is the check. Every image in the stacks has a digest, and a
test fails on one without. After a deploy, press **Update** on the Apps page
to move an installed app to the new pins.


## Notes

The manager publishes Health, Updates and Backups topics while using the dev
mock too. Add or refresh a health check, run an update check, or start a backup
restore check to exercise them through `/api/events`. These topics come from
the real manager services; the mock supplies their normal API dependencies.

The shared shadcn stylesheet is kept in `web/src/styles/shadcn.css`, from
shadcn 4.21.0, with its MIT license alongside it. The app needs this CSS,
not the shadcn CLI and its dependency tree. Refresh the stylesheet deliberately
when updating the shared component styles.
