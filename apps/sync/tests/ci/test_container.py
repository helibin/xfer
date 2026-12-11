#!/usr/bin/env python3
"""Exercise CI orchestration failure cleanup without accessing a Docker daemon."""
import json
import os
from pathlib import Path
import subprocess
import sys
import tempfile
import unittest

ROOT = Path(__file__).resolve().parents[2]


class ContainerTest(unittest.TestCase):
    def test_exit_and_cleanup(self):
        for failure in ("", "create", "start", "test", "copy-artifacts"):
            with self.subTest(failure=failure), tempfile.TemporaryDirectory() as tmp:
                path = Path(tmp)
                docker = path / "docker"
                docker.write_text("#!" + sys.executable + '''
import json, os, sys, tarfile
args = sys.argv[1:]
with open(os.environ["CALL_LOG"], "a") as f:
    f.write(json.dumps(args) + "\\n")
if args[:2] == ["cp", "-"]:
    with tarfile.open(fileobj=sys.stdin.buffer, mode="r|*") as archive:
        names = archive.getnames()
        assert set(names) == {".gitignore", "tracked.txt"}, names
fail = os.environ["FAIL_AT"]
if args[:2] == ["volume", "create"]: print("fixture-volume")
elif args[:2] == ["volume", "inspect"]: print("/var/lib/docker/volumes/fixture-volume/_data")
elif args[0] == "create":
    if fail == "create": sys.exit(9)
    print("fixture-container")
elif args[0] == "start" and fail == "start": sys.exit(9)
elif args[0] == "inspect": print(7 if fail == "test" else 0)
elif args[0] == "cp" and args[1].startswith("fixture-container:") and fail == "copy-artifacts": sys.exit(9)
''')
                docker.chmod(0o700)
                (path / ".gitignore").write_text(".env\ndocker\ncalls.jsonl\nartifacts/\n")
                (path / "tracked.txt").write_text("source fixture")
                (path / ".env").write_text("excluded local fixture")
                subprocess.run(["git", "init", "-q", tmp], check=True)
                subprocess.run(["git", "-C", tmp, "add", ".gitignore", "tracked.txt"], check=True)
                log = path / "calls.jsonl"
                env = dict(os.environ, PATH=tmp + os.pathsep + os.environ["PATH"],
                           CI_IMAGE="harbor.invalid/ci@sha256:fixture", LOCAL_IMAGE="ci:unique",
                           ZOT_TEST_IMAGE="harbor.invalid/zot@sha256:fixture",
                           CALL_LOG=str(log), FAIL_AT=failure)
                result = subprocess.run([str(ROOT / "scripts/ci-container.sh")], cwd=tmp,
                                        env=env, capture_output=True, text=True)
                self.assertEqual(result.returncode == 0, not failure)
                calls = [json.loads(line) for line in log.read_text().splitlines()]
                self.assertIn(["volume", "rm", "fixture-volume"], calls)
                if failure != "create":
                    self.assertIn(["rm", "-f", "fixture-container"], calls)
                    self.assertTrue(any(c[0] == "cp" and c[1].startswith("fixture-container:") for c in calls))
                create = next(c for c in calls if c[0] == "create")
                self.assertEqual(create[create.index("--network") + 1], "host")
                self.assertIn("type=volume,source=fixture-volume,target=/var/lib/docker/volumes/fixture-volume/_data", create)
                self.assertFalse(any("PASSWORD" in c or "TOKEN" in c for c in create))


if __name__ == "__main__":
    unittest.main()
