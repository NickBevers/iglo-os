"""Import Iglo APKs and publish complete signed repository generations."""

import base64
from datetime import datetime, timezone
import filecmp
import hashlib
import io
import ipaddress
import json
import logging
import os
from pathlib import Path
import shutil
import stat
import subprocess
import sys
import time
import uuid
import zipfile

STATE = Path("/var/lib/iglo-fdroid")
SHARE = Path("/data/apps")
ASSETS = Path(__file__).resolve().parent
PACKAGES = ("com.nickbevers.iglomusic", "com.nickbevers.iglogames")
METADATA = {package: ASSETS / f"{package}.yml" for package in PACKAGES}
PRIVATE_NETWORKS = tuple(
    ipaddress.ip_network(cidr) for cidr in ("10.0.0.0/8", "172.16.0.0/12", "192.168.0.0/16")
)
MAX_APK = 64 * 1024 * 1024
ADDRESS_CHECK_INTERVAL = 10 * 60
MAX_REJECTED = 20
MIN_RETRY = 2 * 60
MAX_RETRY = 30 * 60


class Rejected(Exception):
    """A problem with an APK that is safe to describe in the journal."""


class PublishFailed(Exception):
    """A tool or repository failure that leaves the incoming APK in place."""


def command(args, *, cwd=None, env=None, data=None):
    return subprocess.run(
        args, cwd=cwd, env=env, input=data, capture_output=True, check=True
    ).stdout


def repository_url():
    data = json.loads(command(["ip", "-j", "-4", "addr", "show", "dev", "eth0", "scope", "global"]))
    for interface in data:
        for info in interface["addr_info"]:
            address = ipaddress.IPv4Address(info["local"])
            if any(address in network for network in PRIVATE_NETWORKS):
                return f"http://{address}:8794/repo"
    raise PublishFailed("The F-Droid container needs a private IPv4 address")


def connection(url, fingerprint):
    import qrcode

    # F-Droid Client 2.0.3 RepoUriGetter reads the fingerprint query parameter.
    # Checked 2026-12-14. The HTTP URL also works when entered manually.
    link = f"{url}?fingerprint={fingerprint}"
    image = io.BytesIO()
    qrcode.make(link).save(image, format="PNG")
    return {"url": url, "fingerprint": fingerprint, "qrPng": base64.b64encode(image.getvalue()).decode()}


def initialize():
    if (STATE / "config.yml").exists():
        return
    import yaml

    # fdroidserver 2.4.2 init accepts an existing keystore. It writes a
    # password only when it generates a key itself. Checked 2026-12-14.
    directory = STATE / ".init"
    if directory.exists():
        shutil.rmtree(directory)
    directory.mkdir()
    command(
        ["fdroid", "init", "--no-prompt", "--keystore", str(STATE / "repo.p12"), "--repo-keyalias", "fdroid"],
        cwd=directory,
    )
    config = {
        "keystore": str(STATE / "repo.p12"),
        "repo_keyalias": "fdroid",
        "keystorepass": {"env": "FDROID_KEY_STORE_PASS"},
        "keypass": {"env": "FDROID_KEY_PASS"},
    }
    (directory / "config.yml").write_text(yaml.safe_dump(config))
    (directory / "config.yml").replace(STATE / "config.yml")
    shutil.rmtree(directory)


def published_apks(current):
    return {
        package: sorted(
            current.glob(f"repo/{package}_*.apk"),
            key=lambda apk: int(apk.stem.rsplit("_", 1)[1]),
        )
        for package in PACKAGES
    }


def publish(url, fingerprint, credentials, releases):
    import yaml

    generation = STATE.resolve() / f"generation-{uuid.uuid4().hex}"
    generation.mkdir()
    try:
        repo = generation / "repo"
        repo.mkdir()
        (generation / "metadata").mkdir()
        for metadata in METADATA.values():
            shutil.copyfile(metadata, generation / "metadata" / metadata.name)
        config = yaml.safe_load((STATE / "config.yml").read_text())
        config["repo_url"] = url
        config["repo_name"] = "Iglo"
        config["repo_description"] = "Iglo Music and Iglo Games releases for Android."
        (generation / "config.yml").write_text(yaml.safe_dump(config))
        expected = set()
        for package, apks in releases.items():
            for apk in apks[-3:]:
                shutil.copyfile(apk, repo / apk.name)
                expected.add((package, f"/{apk.name}"))
        options = ["--create-metadata"] if not (STATE / "current").is_symlink() else []
        try:
            command(["fdroid", "update", *options], cwd=generation, env=credentials)
        except subprocess.CalledProcessError:
            raise PublishFailed("fdroid update failed while building the signed index") from None
        try:
            index = json.loads((repo / "index-v2.json").read_text())
            # Checked index v2 and SourceCode in fdroidserver 2.4.2 on 2026-12-25.
            indexed = {
                (package, version["file"]["name"])
                for package, app in index["packages"].items()
                for version in app["versions"].values()
            }
        except (FileNotFoundError, ValueError, KeyError, TypeError, AttributeError):
            raise PublishFailed("fdroid update did not produce a readable index") from None
        if indexed != expected or not (repo / "entry.jar").is_file():
            raise PublishFailed("The signed index did not contain every expected release")
        (generation / "connection.json").write_text(json.dumps(connection(url, fingerprint)))
        # Only the static repo tree needs to be readable by the web server.
        generation.chmod(0o755)
        for path in [repo, *repo.rglob("*")]:
            path.chmod(0o755 if path.is_dir() else 0o644)
        # Keep the private metadata and build files out of the web root.
        next_link = STATE / ".next"
        next_link.unlink(missing_ok=True)
        next_link.symlink_to(generation.name)
        next_link.replace(STATE / "current")
    finally:
        if (STATE / "current").resolve() != generation:
            shutil.rmtree(generation)


def snapshot(info):
    return info.st_ino, info.st_size, info.st_mtime_ns, info.st_ctime_ns


def copy_settled(source, destination, before):
    # Finder may still be copying. Skip open or replaced uploads and retry
    # them on the next timer tick.
    if not stat.S_ISREG(before.st_mode) or time.time() - max(before.st_mtime, before.st_ctime) < 60:
        return None
    if before.st_size > MAX_APK or before.st_size == 0:
        raise Rejected("The APK must be between 1 byte and 64 MiB")
    with os.fdopen(os.open(source, os.O_RDONLY | os.O_NOFOLLOW | os.O_NONBLOCK), "rb") as upload:
        if snapshot(os.fstat(upload.fileno())) != snapshot(before):
            return None
        with destination.open("wb") as target:
            remaining = MAX_APK + 1
            while remaining and (chunk := upload.read(min(remaining, 1024 * 1024))):
                target.write(chunk)
                remaining -= len(chunk)
        return bool(remaining) and snapshot(os.fstat(upload.fileno())) == snapshot(before)


def validate(upload, signers):
    # Debian's apksigner verifies APK v2. Pin the full certificate digest
    # here and in the fdroidserver 2.4.2 AllowedAPKSigningKeys metadata.
    try:
        with zipfile.ZipFile(upload) as archive:
            archive.getinfo("AndroidManifest.xml")
    except (zipfile.BadZipFile, KeyError):
        raise Rejected("The file is broken or lacks an APK manifest") from None
    try:
        output = command(["apksigner", "verify", "--print-certs", str(upload)]).decode()
    except subprocess.CalledProcessError as error:
        stderr = error.stderr or b""
        if error.returncode == 1 and (b"DOES NOT VERIFY" in stderr or b"ApkFormatException:" in stderr):
            raise Rejected("The file is broken or its APK signature is invalid") from None
        raise PublishFailed("apksigner could not verify the APK") from None
    digests = [line.split(": ", 1)[1] for line in output.splitlines() if "certificate SHA-256 digest: " in line]
    if len(digests) != 1 or digests[0] not in signers.values():
        raise Rejected("The APK must have one trusted signer")
    from fdroidserver.common import get_apk_id

    try:
        package, version, _ = get_apk_id(str(upload))
    except (zipfile.BadZipFile, KeyError, ValueError, StopIteration):
        raise Rejected("The APK manifest could not be read") from None
    except RuntimeError as error:
        if "<manifest> must be the first element" not in str(error):
            raise
        raise Rejected("The APK manifest could not be read") from None
    if package not in PACKAGES:
        raise Rejected("The APK must be Iglo Music or Iglo Games")
    if digests[0] != signers[package]:
        raise Rejected("The APK signer does not match the release key")
    if not isinstance(version, int) or not 1 <= version <= 2100000000:
        raise Rejected("The APK needs a valid version code")
    return package, version


def reject(source, reason):
    folder = SHARE / "rejected"
    timestamp = datetime.now(timezone.utc).strftime("%Y%m%dT%H%M%S.%fZ")
    # Leave room for the timestamp and extension on shares with a 255 byte limit.
    stem = os.fsencode(source.stem)[:220].decode("utf-8", errors="ignore")
    rejected = folder / f"{timestamp}-{stem}.apk"
    source.rename(rejected)
    logging.warning("Rejected %r. %s", rejected.name, reason)
    prune_rejected(folder)


def prune_rejected(folder):
    files = []
    for entry in folder.glob("*.apk"):
        info = entry.lstat()
        if not stat.S_ISREG(info.st_mode):
            continue
        try:
            when = datetime.strptime(entry.name.split("-", 1)[0], "%Y%m%dT%H%M%S.%fZ").replace(tzinfo=timezone.utc)
            created = when.timestamp()
        except ValueError:
            created = info.st_ctime
        files.append((created, entry))
    for _, old in sorted(files, reverse=True)[MAX_REJECTED:]:
        old.unlink(missing_ok=True)


def import_apk(source, url, fingerprint, credentials, signers):
    upload = STATE / ".incoming.apk"
    before = None
    staged = None
    try:
        before = source.lstat()
        if not copy_settled(source, upload, before):
            return
        package, version = validate(upload, signers)
        releases = published_apks(STATE / "current")
        previous = releases[package]
        destination = f"{package}_{version}.apk"
        if previous and version <= int(previous[-1].stem.rsplit("_", 1)[1]):
            latest = previous[-1]
            if latest.name == destination and filecmp.cmp(upload, latest, shallow=False):
                # Publishing may have succeeded before the inbox was cleared.
                if snapshot(source.lstat()) == snapshot(before):
                    source.unlink()
                return
            raise Rejected("The APK version code must be higher than the latest published release")
        staged = upload.rename(STATE / destination)
        previous.append(staged)
        publish(url, fingerprint, credentials, releases)
        logging.info("Published %s version code %d", package, version)
    except Rejected as error:
        if before is not None and snapshot(source.lstat()) == snapshot(before):
            reject(source, error)
        return
    except FileNotFoundError:
        # The sender can remove an upload before it is picked up.
        if not source.exists():
            return
        raise
    finally:
        upload.unlink(missing_ok=True)
        if staged is not None:
            staged.unlink(missing_ok=True)
    if source.exists() and snapshot(source.lstat()) == snapshot(before):
        source.unlink()


def signing_credentials():
    password = sys.stdin.buffer.read().strip()
    if not password or not (STATE / "repo.p12").is_file():
        raise PublishFailed("Restore the F-Droid signing key and password")
    try:
        certificate = command(
            ["keytool", "-exportcert", "-keystore", str(STATE / "repo.p12"),
             "-alias", "fdroid", "-storepass:file", "/dev/stdin"],
            data=password + b"\n",
        )
    except subprocess.CalledProcessError:
        raise PublishFailed("The F-Droid signing key could not be opened") from None
    fingerprint = hashlib.sha256(certificate).hexdigest()
    credentials = dict(os.environ, FDROID_KEY_STORE_PASS=password.decode(), FDROID_KEY_PASS=password.decode())
    return fingerprint, credentials


def incoming_apks():
    return sorted(path for path in (SHARE / "incoming").glob("*.apk") if not path.name.startswith("."))


def process_uploads():
    for folder in ("incoming", "rejected"):
        path = SHARE / folder
        if not path.exists():
            path.mkdir(exist_ok=True)
        if path.is_symlink() or not path.is_dir():
            raise PublishFailed("Use real incoming and rejected folders on the Apps share")

    current = STATE / "current"
    details = current / "connection.json"
    address_check = STATE / ".address-checked"
    uploads = incoming_apks()
    initialized = details.is_file()
    if not uploads and initialized and address_check.is_file():
        if time.time() - address_check.stat().st_mtime < ADDRESS_CHECK_INTERVAL:
            return

    url = repository_url()
    rebuild = not initialized or json.loads(details.read_text())["url"] != url
    prune_rejected(SHARE / "rejected")
    generation = current.resolve()
    for old in STATE.glob("generation-*"):
        if old.resolve() != generation:
            shutil.rmtree(old)
    if rebuild or uploads:
        fingerprint, credentials = signing_credentials()
        initialize()
        if rebuild:
            publish(url, fingerprint, credentials, published_apks(current))
        if uploads:
            import yaml

            signers = {
                package: yaml.safe_load(path.read_text())["AllowedAPKSigningKeys"][0]
                for package, path in METADATA.items()
            }
            for source in uploads:
                import_apk(source, url, fingerprint, credentials, signers)
    address_check.touch()


def main():
    retry_path = STATE / ".retry.json"
    retry = json.loads(retry_path.read_text()) if retry_path.is_file() else {}
    if time.time() < retry.get("after", 0):
        return
    try:
        process_uploads()
    except Exception as error:
        delay = min(MAX_RETRY, retry.get("delay", MIN_RETRY // 2) * 2)
        pending = retry_path.with_suffix(".tmp")
        pending.write_text(json.dumps({"after": time.time() + delay, "delay": delay}))
        pending.replace(retry_path)
        reason = str(error) if isinstance(error, PublishFailed) else "Check the Apps share and container state"
        raise PublishFailed(f"F-Droid could not update the repository. {reason}. Retrying in {delay // 60} min.") from None
    retry_path.unlink(missing_ok=True)


if __name__ == "__main__":
    logging.basicConfig(level=logging.INFO, format="%(message)s")
    try:
        main()
    except PublishFailed as error:
        sys.exit(str(error))
