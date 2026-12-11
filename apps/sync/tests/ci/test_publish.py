#!/usr/bin/env python3
"""Check publication control flow with a Docker CLI substitute, never a registry."""
import itertools
import json
import os
from pathlib import Path
import subprocess
import sys
import tempfile
import unittest

ROOT = Path(__file__).resolve().parents[2]
VERSION = (ROOT / "VERSION").read_text().strip()


class PublishTest(unittest.TestCase):
    def test_publish_and_failures(self):
        cases = list(itertools.product(("dev-abcdef1", VERSION), ("", "login", "tag", "push")))
        cases += [(VERSION, "tag_latest"), (VERSION, "push_latest")]
        for image_tag, failure in cases:
            with self.subTest(image_tag=image_tag, failure=failure), tempfile.TemporaryDirectory() as tmp:
                directory = Path(tmp)
                docker = directory / "docker"
                docker.write_text("#!" + sys.executable + '''
import json, os, sys
from pathlib import Path
args = sys.argv[1:]
config = Path(os.environ["DOCKER_CONFIG"])
assert config.is_dir() and config.stat().st_mode & 0o777 == 0o700
if args[0] == "login":
    assert sys.stdin.read() == "fixture-password"
    assert "fixture-password" not in " ".join(args)
    (config / "config.json").write_text("fixture credentials")
with open(os.environ["CALL_LOG"], "a") as log:
    log.write(json.dumps({"args": args, "config": str(config)}) + "\\n")
stage = args[0] + ("_latest" if args[-1].endswith(":latest") else "")
sys.exit(1 if stage == os.environ["FAIL_AT"] else 0)
''')
                docker.chmod(0o700)
                log = directory / "calls.jsonl"
                env = dict(os.environ, PATH=tmp + os.pathsep + os.environ["PATH"],
                           LOCAL_IMAGE="registry-sync-ci:fixture-job",
                           REGISTRY="harbor.example.invalid:8443", DOCKER_USER="fixture-user",
                           DOCKER_PASSWORD="fixture-password", IMAGE_TAG=image_tag,
                           CALL_LOG=str(log), FAIL_AT=failure)
                result = subprocess.run([str(ROOT / "scripts/release-image.sh")], env=env,
                                        capture_output=True, text=True)
                calls = [json.loads(line) for line in log.read_text().splitlines()]
                expected = ["login", "tag", "push"]
                if image_tag == VERSION:
                    expected += ["tag_latest", "push_latest"]
                if failure:
                    expected = expected[:expected.index(failure) + 1]
                stages = [c["args"][0] + ("_latest" if c["args"][-1].endswith(":latest") else "") for c in calls]
                self.assertEqual(stages, expected)
                self.assertEqual(result.returncode == 0, not failure)
                self.assertFalse(Path(calls[0]["config"]).exists(), "credentials survived exit")
                self.assertNotIn("fixture-password", result.stdout + result.stderr)
                if not failure:
                    image = "harbor.example.invalid:8443/public/registry-sync:" + image_tag
                    self.assertEqual(calls[0]["args"], ["login", "harbor.example.invalid:8443", "--username", "fixture-user", "--password-stdin"])
                    self.assertEqual(calls[1]["args"], ["tag", "registry-sync-ci:fixture-job", image])
                    self.assertEqual(calls[2]["args"], ["push", image])
                    if image_tag == VERSION:
                        latest = "harbor.example.invalid:8443/public/registry-sync:latest"
                        self.assertEqual(calls[3]["args"], ["tag", image, latest])
                        self.assertEqual(calls[4]["args"], ["push", latest])

    def test_invalid_configuration_stops_before_docker(self):
        major, minor, patch = map(int, VERSION.split("."))
        base = dict(os.environ, REGISTRY="harbor.example.invalid", DOCKER_USER="fixture",
                    DOCKER_PASSWORD="fixture-password", IMAGE_TAG="dev-abcdef1")
        with tempfile.TemporaryDirectory() as tmp:
            marker = Path(tmp) / "unexpected-docker-call"
            docker = Path(tmp) / "docker"
            docker.write_text("#!/bin/sh\ntouch \"" + str(marker) + "\"\nexit 99\n")
            docker.chmod(0o700)
            base["PATH"] = tmp + os.pathsep + os.environ["PATH"]
            for override in ({"REGISTRY": "https://harbor.invalid"}, {"REGISTRY": "host/path"},
                             {"REGISTRY": "-option"}, {"DOCKER_PASSWORD": ""},
                             {"IMAGE_TAG": "dev-abcdef12"}, {"IMAGE_TAG": "latest"},
                             {"IMAGE_TAG": "1.0"}, {"IMAGE_TAG": "01.0.0"},
                             {"IMAGE_TAG": "1.0.0.1"}, {"IMAGE_TAG": VERSION + "-rc.1"},
                             {"IMAGE_TAG": "1.0.0\npush"},
                             {"IMAGE_TAG": f"{major}.{minor}.{patch + 1}"}):
                with self.subTest(override=override):
                    result = subprocess.run([str(ROOT / "scripts/release-image.sh")],
                                            env=dict(base, **override), capture_output=True, text=True)
                    self.assertNotEqual(result.returncode, 0)
                    self.assertFalse(marker.exists(), "invalid configuration reached Docker")
                    self.assertNotIn("fixture-password", result.stdout + result.stderr)



if __name__ == "__main__":
    unittest.main()
