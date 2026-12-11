#!/usr/bin/env python3
"""Validate the exact Relay CI archive set, checksums, metadata and binary targets."""
import hashlib
import json
import platform
from pathlib import Path
import subprocess
import sys
import tarfile
import tempfile

directory, version, commit = Path(sys.argv[1]), sys.argv[2], sys.argv[3]
machines = {
    "darwin-amd64": ("Mach-O 64-bit", "executable", "x86_64"),
    "darwin-arm64": ("Mach-O 64-bit", "executable", "arm64"),
    "linux-amd64": ("ELF 64-bit LSB executable, x86-64",),
    "linux-arm64": ("ELF 64-bit LSB executable, ARM aarch64",),
}
archives = {f"xfer-{target}.tar.gz" for target in machines}
assert {p.name for p in directory.iterdir()} == archives | {p + ".sha256" for p in archives}
host_arch = {"x86_64": "amd64", "aarch64": "arm64"}.get(platform.machine(), platform.machine())
host = platform.system().lower() + "-" + host_arch

with tempfile.TemporaryDirectory(prefix="xfer-ci-verify-") as tmp:
    for target, machine in machines.items():
        archive = directory / f"xfer-{target}.tar.gz"
        digest = hashlib.sha256(archive.read_bytes()).hexdigest()
        assert Path(str(archive) + ".sha256").read_text().split() == [digest, archive.name], archive
        with tarfile.open(archive, "r:gz") as bundle:
            assert sorted(bundle.getnames()) == ["release.json", "xfer"], archive
            assert all(member.isfile() for member in bundle.getmembers()), archive
            metadata = json.load(bundle.extractfile("release.json"))
            assert metadata["version"] == version and metadata["commit"] == commit, metadata
            assert metadata["os"] + "-" + metadata["arch"] == target and metadata["buildTime"], metadata
            binary = Path(tmp) / "xfer"
            binary.write_bytes(bundle.extractfile("xfer").read())
            binary.chmod(0o755)
        description = subprocess.check_output(["file", str(binary)], text=True).strip()
        assert all(part in description for part in machine), description
        info = subprocess.check_output(["go", "version", "-m", str(binary)], text=True)
        assert f"GOOS={metadata['os']}" in info and f"GOARCH={metadata['arch']}" in info, info
        assert "CGO_ENABLED=0" in info, info
        print(f"PASS {archive.name} sha256={digest} {description}", flush=True)
        if target == host:
            runtime = json.loads(subprocess.check_output([str(binary), "version", "--json"], text=True))
            for key in ("version", "commit", "os", "arch", "buildTime"):
                assert runtime[key] == metadata[key], runtime
            print(f"PASS native {target} version: {runtime}", flush=True)
