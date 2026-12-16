# Updates

## Containers and the host

The Updates page checks the Proxmox host and all running containers for updates. Open it with the **Updates** button at the top right, which counts the host packages that wait. App updates are on the Apps page. It uses apt and Docker Compose images.

- **Containers**: once a week (Sunday 04:00 by default), each container with auto-update on gets a snapshot and then its updates. If the update fails, or the container stops, the manager rolls it back to the snapshot. The last 3 snapshots are kept.
- **Proxmox host**: the schedule only checks it. Install host updates from the dashboard. The page tells you when a new kernel needs a reboot, with a **Reboot host…** button. The agent refuses the reboot while an update, an app install, a restore or an Iglo-OS update runs. All containers restart with the host, this page too. When the host has room for it, it gets a snapshot first, so you can roll the update back. See [host snapshots](#host-snapshots).
- **Scoped Photos, Music, Video tools and Gaming containers** never get automatic disk rollback, including through this page. Their NAS data cannot be rewound with the local database or queue. Inspect a failed operation and use the application recovery procedure.
- **The manager itself** is never updated by the schedule, and a failed update of it is not rolled back automatically.
- **Apps of Iglo-OS** run images pinned to a digest, so the weekly run finds no new images for them. Their new versions come with a new Iglo-OS version, through **Update** on the Apps page. Legacy stacks use snapshots; scoped apps export their application data and require deliberate recovery.
- **Update all**: after a deploy, the Overview and the Apps page list the running apps whose version is older than the manager's. **Update all** updates them one at a time, each the same way as its own **Update** button. A failed update is rolled back where a snapshot exists, and the others still go on. An app waits while another operation or a backup runs, for up to an hour, and is then skipped with a notification. An app that was updated by hand in the meantime is not updated again. An app with a newer version than the manager is never offered, so Update all never moves apps back. Stopped apps are left out. The run lives in the manager's memory. A restart of the manager stops it. The agent still finishes an update that already started, but the rollback after a failure is lost, the same as for a single update. Press **Update all** again for the rest. Apps without a version, like Jellyfin, are not counted.

## Host snapshots

Proxmox can't snapshot the host itself, only containers. On a default ext4
install, the system disk of the host (`/`) is a plain LVM volume, `pve/root`,
and the containers live in the thin pool `pve/data`. A classic LVM snapshot of
`pve/root` works there. It uses the free space of the volume group, not the
thin pool, so the space the containers can grow into stays the same.

Before a host update, the host agent:

1. checks that `/` is a plain LVM volume, that the host doesn't boot through
   `proxmox-boot-tool`, and that the volume group has at least 2 GB free;
2. saves the files of the EFI partition (`/boot/efi`) to
   `/var/lib/iglo-agent/host-snapshot/efi.tar`, because GRUB updates write
   there and the partition is not part of `/`;
3. takes the snapshot `iglo-preupdate`, with all free space of the volume group
   up to 8 GB.

If any check fails, the update runs without a snapshot, like before, and the
page says why. If the snapshot itself fails, nothing is updated. An apt
upgrade with a new kernel writes about 1 to 2 GB.

After the update, the Updates page shows the snapshot with two choices:

- **Keep this update** removes the snapshot.
- **Roll back…** puts the EFI files back, asks LVM to merge the snapshot into
  `pve/root`, and restarts the host. LVM merges it while the host starts, so
  the host comes back exactly as before the update, kernel included. All
  containers restart with it. Changes on the host since the snapshot are lost
  too, like Proxmox settings or a container you created in between. The disks
  of the containers don't change.

A failed update never rolls back by itself, because a rollback restarts the
host. The page offers it instead.

While the snapshot exists, every first write to a block of `/` is copied into
it. That costs a little speed, and it fills the snapshot over time. A full
snapshot stops working: the host is fine, but it can't roll back any more. So
the agent removes the snapshot after 2 days, or at once when it is full. The
page shows how full it is. A new host update replaces an old snapshot.

To check it by hand on the host: `lvs pve` lists `iglo-preupdate` with its
origin `root` and how full it is.

Checked against lvm2 2.03.31 on Proxmox VE 9 (Debian 13), on 30 November 2026.

## Notifications

Iglo-OS tells you when an update ran, a backup failed, a health check failed or a console opened. It sends each message to ntfy, if you set it up on the Updates page. It is optional. Alerts are saved locally before delivery. A failed delivery retries from 30 seconds up to 30 minutes apart, including after a restart. The queue holds up to 128 message parts of 3000 bytes, with no credentials. An empty queue makes no network requests or file writes. Changing the ntfy server or topic, or turning ntfy off, discards pending deliveries rather than sending old alerts to the new place. A full queue or a disk error is logged for attention.

### ntfy

[ntfy](https://ntfy.sh) sends push notifications to your phone without Google or Apple. The server and the Android app are open source (Apache-2.0), and free. The F-Droid version of the app never uses Firebase: it keeps its own connection to the server. Checked on 28 October 2026, with ntfy v2.34.0 and the app 1.25.2.

1. Install ntfy from F-Droid.
2. On the Updates page, keep the server `https://ntfy.sh`, press **New topic**, and save.
3. In the app, subscribe to that topic, and press **Send test** on the Updates page.

On ntfy.sh, anyone who knows a topic can read it and send to it. **New topic** makes a random name of 25 characters, so treat it like a password. The messages are short lines like "✅ jellyfin (101): updated", without passwords or keys.

To keep the messages off ntfy.sh, run your own ntfy server and enter its address. With logins on, make an access token with `ntfy token add <user>` and enter it too. The manager keeps the token. It never goes to the browser or to the settings file, and it only goes to the server it was entered for. Your phone has to reach that server, at home or through Tailscale.

Seerr can send its own messages to ntfy, for requests and new media: set it up in Seerr under **Settings > Notifications**.

## Updating Iglo-OS

New versions come from your own machine: tag a version and run
`make deploy HOST=root@<host>`. It runs every check, signs the bundle with your
key, and hands it to the host agent over SSH. See
[deploy to your server](development.md#deploy-to-your-server).

The manager can't start an upgrade, and it doesn't look for new versions. Only
root on the host can, through the agent's root-only socket. The agent only
installs a bundle that is signed with your key, and only a newer version. It
keeps the previous version. The new version has to start and reach the host
agent and Proxmox (`iglo ready`) within about a minute, or the previous version
comes back. When even the previous version doesn't come back, the upgrade says
so: run `iglo-restore` on the host to restore the manager from its last backup.
To do that from away from home, see
[reach the host when the manager is down](tailscale.md#reach-the-host-when-the-manager-is-down).

The Updates page shows the running version, and how the last upgrade went,
with its log.

## Video tools

**Once you update Video tools, you cannot roll back to an older Iglo-OS.**
The older agent writes admission to the old directory. The older installer
fails because the service account has been renamed.

Deploying Iglo-OS updates the manager and agent first. Until you choose
**Update** for **Video tools** on the Apps page, the agent keeps sending
admission to the old worker. It uses the new admission directory as soon as
it exists.

The app update replaces `iglo-inbox` with `iglo-videotools`. It renames the
service account and moves `/var/lib/iglo-inbox` to `/var/lib/iglo-videotools`
only if the destination does not exist. Both queues, staging files, the
admission lease and the TLS certificate move together. The paired PC keeps
working without a new code. Check `iglo-videotools.service` and
`iglo-videotools-remote.socket` in the container after the update.

If both directories exist and the old one still contains a queue, the update
stops before changing either directory. Check both queues and the pairing
certificate before retrying.

## Headscale controller

Headscale updates keep checked local recovery points. A verified local recovery is not overwritten with an older snapshot. Unsupported version changes need a reviewed upgrade path. See [controller updates](headscale.md#updates-backups-and-removal).
