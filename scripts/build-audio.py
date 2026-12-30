"""Stage a pinned FDK-AAC decoder and provide its sources alongside releases."""
import hashlib
import io
import shutil
import subprocess
import sys
import tarfile
import zipfile
from pathlib import Path


ROOT = Path("build/audio")
DEBIAN = "https://deb.debian.org/debian/pool/non-free/f/fdk-aac"
MSYS = "https://repo.msys2.org/mingw"
LINUX = {
    "linux_x64": ("amd64", "x86_64", "5daef9667f60c4693a1ac2a1bd60d50dbd904d6d9e24686682831f6d82e314ef"),
    "linux_arm64": ("arm64", "aarch64", "00c5e5fbc209a7e859765ae0751117c01ace9b809e1bd559cfcbd3d31373d3e5"),
}


def fetch(url, digest):
    path = ROOT / "cache" / url.rsplit("/", 1)[1]
    if path.is_file() and hashlib.sha256(path.read_bytes()).hexdigest() == digest:
        return path
    temp = path.with_suffix(".part")
    subprocess.run(["curl", "-fsSL", "--proto", "=https", "--retry", "3", "-o", temp, url], check=True)
    if hashlib.sha256(temp.read_bytes()).hexdigest() != digest:
        raise SystemExit(f"SHA-256 mismatch: {url}")
    temp.replace(path)
    return path


def sources(directory):
    # Both distributions use the same upstream tarball. Include the MSYS2
    # source package (PKGBUILD and tarball) and Debian's complete packaging.
    msys = fetch(f"{MSYS}/sources/mingw-w64-fdk-aac-2.0.3-1.src.tar.zst",
                 "e231cd5883a3172d4ad2a96fc9133a99722b45a2dfeccfd0d2313f995907d044")
    debian = fetch(f"{DEBIAN}/fdk-aac_2.0.3-1.debian.tar.xz",
                   "2bd01da84a365056493f2eba46490df0953316dfab5f602b80e854249cb77f87")
    original = fetch(f"{DEBIAN}/fdk-aac_2.0.3.orig.tar.gz",
                     "e25671cd96b10bad896aa42ab91a695a9e573395262baed4e4a2ff178d6a3a78")
    with zipfile.ZipFile(ROOT / "fdk-aac-sources.zip", "w") as archive:
        for item in (original, debian, msys):
            archive.writestr(zipfile.ZipInfo(item.name), item.read_bytes())
    with tarfile.open(original) as archive:
        (directory / "LICENSE-fdk-aac").write_bytes(archive.extractfile("fdk-aac-2.0.3/NOTICE").read())
    return f"{DEBIAN}/{original.name}"


def stage(target):
    (ROOT / "cache").mkdir(parents=True, exist_ok=True)
    directory = ROOT / target
    directory.mkdir(exist_ok=True)
    source = sources(directory)
    if target == "windows_x64":
        library = directory / "libfdk-aac-2.dll"
        url = f"{MSYS}/ucrt64/mingw-w64-ucrt-x86_64-fdk-aac-2.0.3-1-any.pkg.tar.zst"
        package = fetch(url, "e08846148086d898d4affa0303a3fcccd0dc97017487017e4cb18dab95a10150")
        cmd = ["zstd", "-dc"] if shutil.which("zstd") else [shutil.which("7zz") or "7z", "x", "-so"]
        payload = subprocess.check_output([*cmd, package])
        member = f"ucrt64/bin/{library.name}"
    else:
        arch, triplet, digest = LINUX[target]
        library = directory / "libfdk-aac.so.2"
        url = f"{DEBIAN}/libfdk-aac2t64_2.0.3-1_{arch}.deb"
        payload = subprocess.check_output(["ar", "p", fetch(url, digest), "data.tar.xz"])
        member = f"./usr/lib/{triplet}-linux-gnu/{library.name}.0.3"
    with tarfile.open(fileobj=io.BytesIO(payload)) as archive:
        data = archive.extractfile(member).read()
        library.write_bytes(data)
    (directory / "NOTICE-fdk-aac").write_text(
        f"FerryVNC uses FDK-AAC 2.0.3 for Apple Screen Sharing audio.\n{url}\n"
        f"Free source code: {source}\nComplete sources and build recipes accompany the release.\n",
        encoding="utf-8")
    print(f"    - name: {library.name}\n      path: {library.as_posix()}")
    print(f'      sha256: "{hashlib.sha256(data).hexdigest()}"')
    print(f"      licenses: [{directory.as_posix()}/LICENSE-fdk-aac, {directory.as_posix()}/NOTICE-fdk-aac]")


if __name__ == "__main__":
    if len(sys.argv) != 2 or sys.argv[1] not in (*LINUX, "windows_x64"):
        raise SystemExit("usage: python3 scripts/build-audio.py windows_x64|linux_x64|linux_arm64")
    stage(sys.argv[1])
