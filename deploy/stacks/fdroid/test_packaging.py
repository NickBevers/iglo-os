import shlex
import unittest
from pathlib import Path


STACK = Path(__file__).resolve().parent
ROOT = STACK.parents[2]


def pushed_files():
    loops = {}
    for line in (STACK / "install.sh").read_text().splitlines():
        line = line.strip()
        if line.startswith("for ") and " in " in line:
            _, variable, _, *values = shlex.split(line.split(";")[0])
            loops["$" + variable] = values
        if line.startswith("pct push "):
            source = shlex.split(line)[3]
            if source.startswith("$STACK_DIR/"):
                name = source[len("$STACK_DIR/"):]
                yield from loops.get(name, [name])


class PackagingTest(unittest.TestCase):
    def test_bundle_and_host_install_include_every_pushed_stack_file(self):
        files = set(pushed_files())
        self.assertIn("com.nickbevers.iglogames.yml", files)
        for path, prefix, destination in (
            ("Makefile", "deploy/stacks/fdroid/", "$(BUNDLE)/stacks/fdroid/"),
            ("deploy/install.sh", "$fdroid_bundle/", "$fdroid_scripts/"),
        ):
            with self.subTest(path=path):
                sources = set()
                for line in (ROOT / path).read_text().splitlines():
                    if line.strip().startswith("install -m 0644 "):
                        args = shlex.split(line)
                        if args[-1] == destination:
                            sources.update(args[3:-1])
                self.assertEqual({prefix + name for name in files} - sources, set())
