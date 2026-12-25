# F-Droid for Iglo Music and Iglo Games

F-Droid serves signed Android releases on port 8794. It uses one core, 512 MiB of
RAM and an 8 GB disk in a Debian 13 container. The repository is a static folder
at `/var/lib/iglo-fdroid/current/repo`. You can copy it to another static host.
Update the repository URL and sign the index again for the new address
before asking phones to add it.

Existing repositories keep their address and fingerprint. Only the name shown
in F-Droid changes from **Iglo Music** to **Iglo**. Phones that already use
the repository keep receiving updates without any setup.

On a local Debian 13 test container limited to one core and 512 MiB, the working
set was 108 MiB idle and peaked at 247 MiB while publishing four v2-signed
4 MiB test APKs in 42 seconds.

The repository uses HTTP on the private LAN. F-Droid pins the signing certificate
and checks the APK hashes from the signed index. The Iglo-OS local CA serves
the manager and its proxy names. The phone connects directly to this container
without needing that CA. The same address works through the existing Tailscale
subnet route. Reserve the container's IPv4 address in DHCP so the saved link
keeps working.

## Install

Create a dedicated SMB share called **Apps** on the NAS. In Iglo-OS, open
**Server → Storage**, connect it with the **apps** role and allow writes.
Install **F-Droid** from **Apps**. The installer creates `incoming` and
`rejected` in the share. The guest sees them at `/data/apps/incoming` and
`/data/apps/rejected`.

## Publish a release from the Mac

Both apps require Android 8 or later and use the same release key.
The importer accepts only these packages.

| App | Package | Build directory |
| --- | --- | --- |
| Iglo Music | `com.nickbevers.iglomusic` | `iglo-music/android` |
| Iglo Games | `com.nickbevers.iglogames` | `iglo-games/android` |

Iglo Music 0.3.0 has version code 5. Iglo Games starts at 0.1.0 with
version code 1. Raise the version code for the app you publish.

1. In the app’s build directory, run `./gradlew :app:assembleRelease`.
2. In Finder, copy `app/build/outputs/apk/release/app-release.apk` into
   `Apps/incoming` on the NAS.
3. The timer checks once a minute and waits at least 60 seconds after the last
   file change. It skips dotfiles such as Finder's AppleDouble files and
   checks the APK signature and package. Each app keeps its three latest
   releases. A new APK must have a higher version code than the latest
   release of that app. The importer clears an exact copy of that release
   from incoming.
4. Check `Apps/rejected` and `journalctl -u iglo-fdroid-import.service` for
   rejected files. They keep the original file name with a UTC timestamp,
   and the folder keeps the newest 20. When a signing tool fails, the APK
   stays in incoming. Retry delays start at two minutes and double up to
   30 minutes.

The APK release key stays on the Mac. The installer uses Debian 13's
`fdroidserver` (AGPL-3.0) and accepts versions from 2.4.2 up to the end of
the 2.4 series, including Debian stable revisions. Its init, signed index and
`AllowedAPKSigningKeys` were checked against 2.4.2 on 2026-12-14. Debian
installs apksigner for APK v2 verification and a headless JDK for index signing.
[Debian package](https://packages.debian.org/trixie/fdroidserver)

## Idle work

With an empty incoming folder, the timer starts one small Python process per
minute. It checks files and the retry clock, and runs an IP address check
about once every ten minutes. Signing, APK parsing and QR rendering load
their libraries only when needed.

An open F-Droid page makes zero periodic requests per minute and does not
refetch on window focus. It fetches on entry when its details are more than
five minutes old. The agent shares cached details for 30 seconds per guest.
Even with continuous requests, it runs at most two `pct exec` and two
`pct config` calls per minute for that guest, apart from cache invalidation
after app operations.

## Add the repository to a phone

In Iglo-OS, open **Apps → F-Droid**. In the F-Droid client, open
**Repositories** and scan the QR code. You can also paste the displayed link.
Compare the fingerprint before adding the repository. Then find **Iglo Music** or **Iglo Games**
and install it. F-Droid can update an existing copy when its APK carries the
same signer and a higher version code.

The link uses `http://<container-ip>:8794/repo?fingerprint=<sha256>`. F-Droid
Client 2.0.3 reads this query parameter and keeps the `/repo` path. Checked
2026-12-14. [F-Droid Client source](https://gitlab.com/fdroid/fdroidclient/-/blob/2.0.3/libs/database/src/main/java/org/fdroid/repo/RepoUriGetter.kt)

## Back up the repository identity

The repository has its own signing key. The encrypted PKCS#12 file is
`/var/lib/iglo/fdroid/repo.p12` on the Proxmox host. Iglo-OS keeps that file
when you remove the app and reuses it on reinstall. The guest copy at
`/var/lib/iglo-fdroid/repo.p12` and the published releases are included in
Proxmox backups when the Iglo backup job includes the F-Droid guest. The
manager data export covers only the manager.
Reinstalling starts with an empty index. Restore the container backup to
recover the previous releases, or republish the latest release from the Mac.

The host seals the password at
`/etc/iglo/credentials/host/fdroid_repo_password.cred` with systemd credentials.
There is a separate sealed runtime copy for the guest. The password stays out
of container backups. For recovery on another host, back up the PKCS#12 file
and save the password in an encrypted export while the original host can
still unseal it. For example, on the original host as root, with GnuPG
installed and with an encrypted backup passphrase ready:

```bash
set -o pipefail
umask 077
systemd-creds decrypt --name=fdroid_repo_password \
  /etc/iglo/credentials/host/fdroid_repo_password.cred - |
  gpg --symmetric --output fdroid-repo-password.gpg
```

On a replacement host, restore `repo.p12` to `/var/lib/iglo/fdroid/` under
root ownership with mode 0600. Before installing F-Droid, seal the restored
password on the replacement host:

```bash
set -o pipefail
source /usr/local/lib/iglo/secrets.sh
gpg --decrypt fdroid-repo-password.gpg | host_secret_put fdroid_repo_password
```

If you lose the signing identity, install a fresh repository and remove and
add it again on each phone. Installed APKs keep their original
release signature.

## Run the importer tests

Run `python3 -B -m unittest discover -s deploy/stacks/fdroid` from the
repository root. The tests stub F-Droid tools and also run under `make test`.
