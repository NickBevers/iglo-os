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
        self.source = self.share / "incoming" / "app-release.apk"
        self.source.write_bytes(b"test APK")

    def publish_layout(self, version, name="previous"):
        repo = self.state / name / "repo"
        repo.mkdir(parents=True)
        apk = repo / f"{repository.PACKAGE}_{version}.apk"
        apk.write_bytes(b"previous APK")
        self.current.symlink_to(repo.parent.name)
        return apk

    def import_release(self):
        repository.import_apk(self.source, self.url, self.fingerprint, {}, self.signer)

    def test_validate_signer(self):
        with zipfile.ZipFile(self.source, "w") as archive:
            archive.writestr("AndroidManifest.xml", b"fixture")
        common = types.ModuleType("fdroidserver.common")
        common.get_apk_id = lambda _: (repository.PACKAGE, 5, "0.3.0")
        with patch.dict(sys.modules, {"fdroidserver.common": common}), patch.object(repository, "command") as run:
            run.return_value = f"Signer #1 certificate SHA-256 digest: {self.signer}\n".encode()
            self.assertEqual(repository.validate(self.source, self.signer), 5)
            with self.assertRaisesRegex(repository.Rejected, "signer"):
                repository.validate(self.source, "c" * 64)
            run.return_value += run.return_value.replace(b"#1", b"#2")
            with self.assertRaisesRegex(repository.Rejected, "signer"):
                repository.validate(self.source, self.signer)
            run.side_effect = subprocess.CalledProcessError(1, ["apksigner"], stderr=b"DOES NOT VERIFY")
            with self.assertRaisesRegex(repository.Rejected, "signature"):
                repository.validate(self.source, self.signer)
            run.side_effect = subprocess.CalledProcessError(-9, ["apksigner"])
            with self.assertRaises(repository.PublishFailed):
                repository.validate(self.source, self.signer)

    def test_broken_file_rejected_before_signer(self):
        with patch.object(repository, "command") as run:
            with self.assertRaisesRegex(repository.Rejected, "broken"):
                repository.validate(self.source, self.signer)
            run.assert_not_called()

    def test_equal_or_lower_version(self):
        latest = self.publish_layout(5)
        with patch.object(repository.time, "time", return_value=self.source.stat().st_ctime + 61), \
                patch.object(repository, "validate") as validate, patch.object(repository, "publish") as publish:
            for version in (5, 4):
                with self.subTest(version=version):
                    self.source.write_bytes(b"different APK")
                    validate.return_value = version
                    with self.assertLogs(level="WARNING"):
                        self.import_release()
                    self.assertFalse(self.source.exists())
            self.source.write_bytes(latest.read_bytes())
            validate.return_value = 5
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

    def test_keep_three_and_swap_current_after_signing(self):
        latest = self.publish_layout(4)
        old_generation = self.current.resolve()
        history = []
        for version in (1, 2, 3, 4, 5):
            apk = latest.parent / f"{repository.PACKAGE}_{version}.apk"
            apk.write_bytes(str(version).encode())
            history.append(apk)
        (self.state / "config.yml").write_text("{}")
        yaml = types.SimpleNamespace(safe_load=json.loads, safe_dump=json.dumps)

        def sign(args, cwd, env):
            self.assertEqual(args, ["fdroid", "update"])
            self.assertEqual(self.current.resolve(), old_generation)
            repo = cwd / "repo"
            self.assertEqual({apk.name for apk in repo.glob("*.apk")}, {p.name for p in history[-3:]})
            versions = {apk.name: {"file": {"name": f"/{apk.name}"}} for apk in repo.glob("*.apk")}
            (repo / "index-v2.json").write_text(json.dumps({"packages": {repository.PACKAGE: {"versions": versions}}}))
            (repo / "entry.jar").write_bytes(b"signed index")
            return b""

        with patch.dict(sys.modules, {"yaml": yaml}), patch.object(repository, "command", side_effect=sign), \
                patch.object(repository, "connection", return_value={"url": self.url}):
            repository.publish(self.url, self.fingerprint, {}, history[:-1], history[-1])
        self.assertTrue(self.current.is_symlink())
        self.assertNotEqual(self.current.resolve(), old_generation)
        self.assertEqual((self.current / "repo" / "entry.jar").read_bytes(), b"signed index")
        self.assertEqual({apk.name for apk in (self.current / "repo").glob("*.apk")}, {p.name for p in history[-3:]})

    def test_tool_failure_preserves_apk_and_current_with_backoff(self):
        latest = self.publish_layout(4)
        old_generation = self.current.resolve()
        (self.state / "config.yml").write_text("{}")
        start = self.source.stat().st_ctime + 61
        yaml = types.SimpleNamespace(safe_load=json.loads, safe_dump=json.dumps)

        with patch.dict(sys.modules, {"yaml": yaml}), patch.object(repository, "validate", return_value=5), \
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
