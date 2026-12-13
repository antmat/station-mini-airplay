"""Assemble the private runtime and cross-compile the station program."""
import hashlib
import io
import os
from pathlib import Path
import shutil
import subprocess
import tarfile

os.chdir(Path(__file__).resolve().parent)
cache, out, notes = Path("tmp"), Path("dist"), Path("notices")
lib = out / "lib"
for folder in [cache, lib, notes]:
    folder.mkdir(parents=True, exist_ok=True)
cli = "https://github.com/music-assistant/airplay-cli/releases/download/v0.5.28/"
debian = "https://deb.debian.org/debian/pool/main/g/"


def fetch(name, url, sha):
    path = cache / name
    if not path.exists():
        part = path.with_suffix(".part")
        subprocess.run(["curl", "-fsSL", "--proto", "=https", "--max-time", "120",
                        "--retry", "2", url, "-o", part], check=True)
        part.replace(path)
    if hashlib.sha256(path.read_bytes()).hexdigest() != sha:
        raise SystemExit(f"SHA256 mismatch for {path}")
    return path


def libs(name, suffix, sha, mapping):
    path = fetch(name, debian + suffix, sha)
    data = subprocess.check_output(["ar", "-p", path, "data.tar.xz"])
    with tarfile.open(fileobj=io.BytesIO(data), mode="r:xz") as archive:
        for member, dest in mapping.items():
            entry = archive.getmember("./" + member)
            if not entry.isfile():
                raise SystemExit(f"Unexpected archive entry {entry.name}")
            dest.write_bytes(archive.extractfile(entry).read())
            dest.chmod(0o755 if dest.name.startswith("ld-") else 0o644)


libs("libc6.deb", "glibc/libc6_2.36-9+deb12u14_arm64.deb",
     "01f4330719fd4f65580e16ea5a0527f372fca750e8f588d26deaf09f2d3b1cf4", {
         "lib/aarch64-linux-gnu/ld-linux-aarch64.so.1": lib / "ld-linux-aarch64.so.1",
         "lib/aarch64-linux-gnu/libc.so.6": lib / "libc.so.6",
         "lib/aarch64-linux-gnu/libm.so.6": lib / "libm.so.6",
         "usr/share/doc/libc6/copyright": notes / "libc6.copyright",
     })
libs("libgcc.deb", "gcc-12/libgcc-s1_12.2.0-14+deb12u1_arm64.deb",
     "576926b283613db80168ddf76380a3bd877602778cf0d226caa7bfbfa71eacf3", {
         "lib/aarch64-linux-gnu/libgcc_s.so.1": lib / "libgcc_s.so.1",
     })
libs("libstd.deb", "gcc-12/libstdc++6_12.2.0-14+deb12u1_arm64.deb",
     "26e138c677a985775331373828a6c286c551ff397cb735d00e2383cb273d1cb2", {
         "usr/lib/aarch64-linux-gnu/libstdc++.so.6.0.30": lib / "libstdc++.so.6",
     })
libs("gcc.deb", "gcc-12/gcc-12-base_12.2.0-14+deb12u1_arm64.deb",
     "674cf6cba6d432bd200c45fe866c1652c7a53523cc2e7a613e05bc4abf7b5440", {
         "usr/share/doc/gcc-12-base/copyright": notes / "gcc.copyright",
     })
for name, remote, sha, target in [
    ("cliairplay", "cliairplay-linux-aarch64",
     "1af66727725cfcdada9a6449c1505bc00a5f5d728ce49fc9061f2222718df6cd", out / "cliairplay"),
    ("cli-license", "LICENSE",
     "3972dc9744f6499f0f9b2dbf76696f2ae7ad8af9b23dde66d6af86c9dfb36986", notes / "cliairplay.LICENSE"),
    ("cli-notices", "THIRD_PARTY_NOTICES.md",
     "af63620f15cde1ab3757d0c53c84c32e33afbfd1c89dc6491d645dcae532a875", notes / "THIRD_PARTY_NOTICES.md")
]:
    shutil.copyfile(fetch(name, cli + remote, sha), target)
(out / "cliairplay").chmod(0o755)
subprocess.run(["sh", "-c", "GOOS=linux GOARCH=arm64 CGO_ENABLED=0 go build "
                "-trimpath -ldflags='-s -w' -o dist/station-airplay ."], check=True)
for path in sorted([out / "station-airplay", out / "cliairplay", *lib.iterdir()]):
    print(hashlib.sha256(path.read_bytes()).hexdigest(), path)

import json
import zipfile

subprocess.run(["sh", "-c", "GOOS=linux GOARCH=arm64 CGO_ENABLED=0 go build "
                "-trimpath -tags=homebrew -ldflags='-s -w' -o dist/plugin.elf ."], check=True)
manifest = json.loads(Path("manifest.json").read_text())
module = (out / "plugin.elf").read_bytes()
if len(module) > 24 << 20:
    raise SystemExit("Native module exceeds Homebrew limit")
manifest["module_sha256"] = hashlib.sha256(module).hexdigest()
archive = out / ("mini-airplay-out-" + manifest["version"] + ".aliceplugin")
with zipfile.ZipFile(archive, "w", zipfile.ZIP_DEFLATED, compresslevel=9) as package:
    def add(name, data):
        info = zipfile.ZipInfo(name, (2026, 12, 13, 0, 0, 0))
        info.external_attr = (0o100700 if name == "plugin.elf" else 0o100600) << 16
        package.writestr(info, data, compress_type=zipfile.ZIP_DEFLATED, compresslevel=9)
    add("manifest.json", json.dumps(manifest, ensure_ascii=False))
    add("plugin.elf", module)
    add("README.md", Path("README.md").read_bytes())
    add("LICENSE", b"\n\n".join(f.read_bytes() for f in sorted(notes.iterdir()) if f.is_file()))
if archive.stat().st_size > 16 << 20:
    raise SystemExit("Package exceeds Homebrew limit")
print(hashlib.sha256(archive.read_bytes()).hexdigest(), archive)
