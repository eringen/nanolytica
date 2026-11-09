#!/usr/bin/env python3
"""Build a CGO-free binary with all dashboard assets and package it for releases."""
import hashlib
import os
from pathlib import Path
import re
import shutil
import subprocess
import tarfile
import tempfile
import zipfile

root = Path(__file__).resolve().parent.parent
os.chdir(root)
target_os = os.environ.get("GOOS") or subprocess.check_output(["go", "env", "GOOS"], text=True).strip()
target_arch = os.environ.get("GOARCH") or subprocess.check_output(["go", "env", "GOARCH"], text=True).strip()
version = os.environ.get("VERSION", "dev")
commit = subprocess.check_output(["git", "rev-parse", "--short", "HEAD"], text=True).strip()
if not all(re.fullmatch(r"[A-Za-z0-9._-]+", value) for value in (target_os, target_arch, version)):
    raise SystemExit("Invalid build target or version")
dest = root / "dist"
dest.mkdir(exist_ok=True)
name = f"nanolytica_{version}_{target_os}_{target_arch}"
with tempfile.TemporaryDirectory(prefix="nanolytica-release-") as temp:
    stage = Path(temp) / name
    stage.mkdir()
    binary = stage / ("nanolytica.exe" if target_os == "windows" else "nanolytica")
    env = dict(os.environ, GOOS=target_os, GOARCH=target_arch, CGO_ENABLED="0")
    subprocess.run(["go", "build", "-trimpath", "-tags=embed", "-ldflags", f"-s -w -X main.Version={version} -X main.Commit={commit}", "-o", str(binary), "."], env=env, check=True)
    for filename in ("LICENSE", "README.md", ".env.example"):
        shutil.copy2(root / filename, stage / filename)
    if target_os == "windows":
        archive = dest / f"{name}.zip"
        with zipfile.ZipFile(archive, "w", zipfile.ZIP_DEFLATED) as output:
            for item in sorted(stage.iterdir()):
                output.write(item, f"{name}/{item.name}")
    else:
        archive = dest / f"{name}.tar.gz"
        with tarfile.open(archive, "w:gz") as output:
            output.add(stage, arcname=name)
    digest = hashlib.sha256(archive.read_bytes()).hexdigest()
    archive.with_name(archive.name + ".sha256").write_text(f"{digest}  {archive.name}\n")
    print(archive.relative_to(root))
