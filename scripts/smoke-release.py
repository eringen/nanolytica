#!/usr/bin/env python3
"""Start the packaged executable with isolated data and verify embedded assets."""
import hashlib
import json
import os
from pathlib import Path
import platform
import secrets
import shutil
import socket
import subprocess
import tarfile
import tempfile
import time
import urllib.request
import zipfile

root = Path(__file__).resolve().parent.parent
system = {"Linux": "linux", "Darwin": "darwin", "Windows": "windows"}[platform.system()]
arch = {"x86_64": "amd64", "AMD64": "amd64", "arm64": "arm64", "aarch64": "arm64"}[platform.machine()]
extension = "zip" if system == "windows" else "tar.gz"
archives = list((root / "dist").glob(f"nanolytica_*_{system}_{arch}.{extension}"))
if len(archives) != 1:
    raise SystemExit(f"Expected one {system}/{arch} archive, found {len(archives)}")
archive = archives[0]
expected = archive.with_name(archive.name + ".sha256").read_text().split()[0]
assert hashlib.sha256(archive.read_bytes()).hexdigest() == expected, "Checksum mismatch"
with tempfile.TemporaryDirectory(prefix="nanolytica-smoke-") as directory:
    stage = Path(directory)
    if extension == "zip":
        with zipfile.ZipFile(archive) as package:
            package.extractall(stage)
    else:
        with tarfile.open(archive) as package:
            for member in package.getmembers():
                target = (stage / member.name).resolve()
                if stage.resolve() not in target.parents:
                    raise ValueError("Invalid archive path")
                if member.isdir():
                    target.mkdir(parents=True, exist_ok=True)
                elif member.isfile():
                    target.parent.mkdir(parents=True, exist_ok=True)
                    with package.extractfile(member) as source, target.open("wb") as dest:
                        shutil.copyfileobj(source, dest)
                    target.chmod(member.mode & 0o777)
                else:
                    raise ValueError("Unexpected archive entry")
    binary = next(stage.glob("*/nanolytica.exe" if system == "windows" else "*/nanolytica"))
    with socket.socket() as listener:
        listener.bind(("127.0.0.1", 0))
        port = listener.getsockname()[1]
    origin = f"http://127.0.0.1:{port}"
    env = dict(os.environ, PORT=str(port), BASE_URL=origin, NANOLYTICA_MODE="all", SMTP_HOST="", GEOIP_DB="",
               NANOLYTICA_USERNAME="admin", NANOLYTICA_PASSWORD=secrets.token_hex(24), SESSION_SECRET=secrets.token_hex(32),
               NANOLYTICA_DB_PATH=str(stage / "data" / "legacy.db"), NANOLYTICA_USER_DB=str(stage / "data" / "users.sqlite"),
               NANOLYTICA_ANALYTICS_DB=str(stage / "data" / "analytics.sqlite"))
    with (stage / "server.log").open("w+") as log:
        process = subprocess.Popen([str(binary)], cwd=stage, env=env, stdout=log, stderr=log)
        try:
            for attempt in range(60):
                if process.poll() is not None:
                    raise RuntimeError(f"Server exited with {process.returncode}")
                try:
                    with urllib.request.urlopen(origin + "/health", timeout=2) as response:
                        assert json.load(response)["status"] == "ok"
                    break
                except OSError:
                    time.sleep(0.5)
            else:
                raise RuntimeError("Server did not become healthy")
            for asset in ["/login", "/static/js/dashboard.min.js", "/static/fonts/inter.woff2", "/static/wasm/wllama-single-thread.wasm"]:
                with urllib.request.urlopen(origin + asset, timeout=10) as response:
                    assert response.status == 200 and response.read(1), asset
            subprocess.run([str(binary), "-health"], env=env, check=True, timeout=10)
        except Exception:
            log.flush()
            log.seek(0)
            print(log.read())
            raise
        finally:
            if process.poll() is None:
                process.terminate()
                try:
                    process.wait(timeout=15)
                except subprocess.TimeoutExpired:
                    process.kill()
                    process.wait()
print(f"Release smoke test passed: {system}/{arch}")
