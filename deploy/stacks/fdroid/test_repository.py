import json
from pathlib import Path
import subprocess
import sys
import tempfile
import types
import unittest
from unittest.mock import patch
import zipfile

import repository

MUSIC = "com.nickbevers.iglomusic"
GAMES = "com.nickbevers.iglogames"


class RepositoryTest(unittest.TestCase):
    def setUp(self):
        temporary = tempfile.TemporaryDirectory()
        self.addCleanup(temporary.cleanup)
        root = Path(temporary.name)
        self.state = root / "state"
        self.share = root / "apps"
        self.state.mkdir()
        (self.share / "incoming").mkdir(parents=True)
        (self.share / "rejected").mkdir()
        settings = patch.multiple(repository, STATE=self.state, SHARE=self.share)
        settings.start()
        self.addCleanup(settings.stop)
        self.current = self.state / "current"
        self.url = "http://192.168.1.230:8794/repo"
        self.fingerprint = "a" * 64
        self.signer = "b" * 64
        self.signers = {MUSIC: self.signer, GAMES: self.signer}
        self.source = self.share / "incoming" / "app-release.apk"
        self.source.write_bytes(b"test APK")

    def publish_layout(self, version, name="previous"):
        repo = self.state / name / "repo"
        repo.mkdir(parents=True)
        apk = repo / f"{MUSIC}_{version}.apk"
        apk.write_bytes(b"previous APK")
        self.current.symlink_to(repo.parent.name)
        return apk

    def import_release(self):
        repository.import_apk(self.source, self.url, self.fingerprint, {}, self.signers)

    def test_validate_signer(self):
        with zipfile.ZipFile(self.source, "w") as archive:
            archive.writestr("AndroidManifest.xml", b"fixture")
        common = types.ModuleType("fdroidserver.common")
        common.get_apk_id = lambda _: (MUSIC, 5, "0.3.0")
        with patch.dict(sys.modules, {"fdroidserver.common": common}), patch.object(repository, "command") as run:
            run.return_value = f"Signer #1 certificate SHA-256 digest: {self.signer}\n".encode()
            self.assertEqual(repository.validate(self.source, self.signers), (MUSIC, 5))
            with self.assertRaisesRegex(repository.Rejected, "signer"):
                repository.validate(self.source, {MUSIC: "c" * 64})
            run.return_value += run.return_value.replace(b"#1", b"#2")
            with self.assertRaisesRegex(repository.Rejected, "signer"):
                repository.validate(self.source, self.signers)
            run.side_effect = subprocess.CalledProcessError(1, ["apksigner"], stderr=b"DOES NOT VERIFY")
            with self.assertRaisesRegex(repository.Rejected, "signature"):
                repository.validate(self.source, self.signers)
            run.side_effect = subprocess.CalledProcessError(-9, ["apksigner"])
            with self.assertRaises(repository.PublishFailed):
                repository.validate(self.source, self.signers)

    def test_broken_file_rejected_before_signer(self):
        with patch.object(repository, "command") as run:
            with self.assertRaisesRegex(repository.Rejected, "broken"):
                repository.validate(self.source, self.signers)
            run.assert_not_called()

    def test_equal_or_lower_version(self):
        latest = self.publish_layout(5)
        with patch.object(repository.time, "time", return_value=self.source.stat().st_ctime + 61), \
                patch.object(repository, "validate") as validate, patch.object(repository, "publish") as publish:
            for version in (5, 4):
                with self.subTest(version=version):
                    self.source.write_bytes(b"different APK")
                    validate.return_value = MUSIC, version
                    with self.assertLogs(level="WARNING"):
                        self.import_release()
                    self.assertFalse(self.source.exists())
            self.source.write_bytes(latest.read_bytes())
            validate.return_value = MUSIC, 5
            self.import_release()
            self.assertFalse(self.source.exists())
            publish.assert_not_called()
        self.assertEqual(len(list((self.share / "rejected").glob("*-app-release.apk"))), 2)

    def test_skip_unsettled_or_changing_file(self):
        before = self.source.lstat()
        target = self.state / "upload.apk"
        with patch.object(repository.time, "time", return_value=before.st_ctime + 30):
            self.assertFalse(repository.copy_settled(self.source, target, before))
        self.assertFalse(target.exists())
        self.source.write_bytes(b"growing APK")
        with patch.object(repository.time, "time", return_value=before.st_ctime + 61):
            self.assertFalse(repository.copy_settled(self.source, target, before))
        self.assertFalse(target.exists())

    def test_idle_ignores_dotfiles_without_running_tools(self):
        self.source.unlink()
        (self.source.parent / "._app-release.apk").write_bytes(b"AppleDouble")
        self.publish_layout(5)
        (self.current / "connection.json").write_text(json.dumps({"url": self.url}))
        (self.state / ".address-checked").touch()
        with patch.object(repository, "command") as run, patch.object(repository, "import_apk") as import_apk:
            repository.main()
            run.assert_not_called()
            import_apk.assert_not_called()
        self.assertEqual(repository.incoming_apks(), [])
        self.source.write_bytes(b"APK")
        self.assertEqual(repository.incoming_apks(), [self.source])

    def test_installer_pushes_both_metadata_files(self):
        installer = (repository.ASSETS / "install.sh").read_text()
        for package in (MUSIC, GAMES):
            self.assertIn(
                f'pct push "$CT_ID" "$STACK_DIR/{package}.yml" /usr/local/lib/iglo-fdroid/{package}.yml --perms 0644',
                installer,
            )

    def test_import_keeps_three_releases_per_package(self):
        self.publish_layout(8)
        (self.state / "config.yml").write_text("{}")
        yaml = types.SimpleNamespace(safe_load=json.loads, safe_dump=json.dumps)
        common = types.ModuleType("fdroidserver.common")

        def command(args, *, cwd=None, env=None):
            if args[0] == "apksigner":
                return f"Signer #1 certificate SHA-256 digest: {self.signer}\n".encode()
            self.assertEqual(args, ["fdroid", "update"])
            self.assertEqual(self.current.resolve(), old_generation)
            repo = cwd / "repo"
            packages = {}
            for package, name in ((MUSIC, "Iglo Music"), (GAMES, "Iglo Games")):
                metadata = (cwd / "metadata" / f"{package}.yml").read_text()
                self.assertIn(f"AutoName: {name}", metadata)
                versions = {
                    apk.name: {"file": {"name": f"/{apk.name}"}}
                    for apk in repo.glob(f"{package}_*.apk")
                }
                if versions:
                    packages[package] = {"versions": versions}
            (repo / "index-v2.json").write_text(json.dumps({"packages": packages}))
            (repo / "entry.jar").write_bytes(b"signed index")

        def upload(package, version):
            common.get_apk_id = lambda _: (package, version, "0.1.0")
            with zipfile.ZipFile(self.source, "w") as archive:
                archive.writestr("AndroidManifest.xml", b"fixture")
            self.import_release()
            self.assertFalse(self.source.exists())

        with patch.dict(sys.modules, {"yaml": yaml, "fdroidserver.common": common}), \
                patch.object(repository, "command", side_effect=command), \
                patch.object(repository.time, "time", return_value=self.source.stat().st_ctime + 61), \
                patch.object(repository, "connection", return_value={"url": self.url}):
            for package, version in ((MUSIC, 9), (GAMES, 1), (MUSIC, 10), (GAMES, 2),
                                     (GAMES, 3), (GAMES, 4), (MUSIC, 11)):
                old_generation = self.current.resolve()
                upload(package, version)
                self.assertNotEqual(self.current.resolve(), old_generation)
                self.assertTrue((self.current / "repo" / f"{package}_{version}.apk").is_file())
            old_generation = self.current.resolve()
            for package, version in ((MUSIC, 7), (GAMES, 3), (GAMES + ".debug", 12)):
                with self.assertLogs(level="WARNING"):
                    upload(package, version)
                self.assertEqual(self.current.resolve(), old_generation)
        self.assertEqual(len(list((self.share / "rejected").glob("*.apk"))), 3)
        self.assertEqual((self.current / "repo" / "entry.jar").read_bytes(), b"signed index")
        expected = {f"{MUSIC}_{v}.apk" for v in (9, 10, 11)} | {f"{GAMES}_{v}.apk" for v in (2, 3, 4)}
        self.assertEqual({apk.name for apk in (self.current / "repo").glob("*.apk")}, expected)

    def test_tool_failure_preserves_apk_and_current_with_backoff(self):
        latest = self.publish_layout(4)
        old_generation = self.current.resolve()
        (self.state / "config.yml").write_text("{}")
        start = self.source.stat().st_ctime + 61
        yaml = types.SimpleNamespace(safe_load=json.loads, safe_dump=json.dumps)

        with patch.dict(sys.modules, {"yaml": yaml}), patch.object(repository, "validate", return_value=(MUSIC, 5)), \
                patch.object(repository, "process_uploads", side_effect=self.import_release), \
                patch.object(repository.time, "time", return_value=start) as clock, \
                patch.object(repository, "command", side_effect=subprocess.CalledProcessError(-9, ["fdroid"])) as run:
            with self.assertRaisesRegex(repository.PublishFailed, "Retrying in 2 min"):
                repository.main()
            self.assertEqual(self.current.resolve(), old_generation)
            self.assertEqual(self.source.read_bytes(), b"test APK")
            self.assertEqual(list((self.share / "rejected").iterdir()), [])
            self.assertEqual(list(self.state.glob("generation-*")), [])
            self.assertEqual(latest.read_bytes(), b"previous APK")
            clock.return_value = start + 60
            repository.main()
            self.assertEqual(run.call_count, 1)
            clock.return_value = start + 120
            with self.assertRaisesRegex(repository.PublishFailed, "Retrying in 4 min"):
                repository.main()
            self.assertTrue(self.source.exists())

        with patch.object(repository, "process_uploads") as process, \
                patch.object(repository.time, "time", return_value=start + 360):
            repository.main()
            process.assert_called_once()
            self.assertFalse((self.state / ".retry.json").exists())

    def test_rejected_names_and_retention(self):
        with self.assertLogs(level="WARNING"):
            for number in range(22):
                source = self.source.parent / f"release-{number:02}.apk"
                source.write_bytes(b"APK")
                repository.reject(source, "bad signature")
        files = list((self.share / "rejected").iterdir())
        self.assertEqual(len(files), 20)
        newest = next(path for path in files if path.name.endswith("-release-21.apk"))
        self.assertRegex(newest.name, r"^\d{8}T\d{6}\.\d{6}Z-release-21\.apk$")
        self.assertFalse(any(path.name.endswith("-release-00.apk") for path in files))


if __name__ == "__main__":
    unittest.main()
