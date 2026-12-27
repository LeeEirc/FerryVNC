"""Stage the Windows x64 GnuTLS runtime and print NSGo library entries.

Run from the repository root. Only read pinned files from MSYS2 packages.
No installation, DLL execution or access to a system MSYS2 tree is needed.
"""
import hashlib
import io
import shutil
import subprocess
import sys
import tarfile
import zipfile
from pathlib import Path


CACHE = Path("build/gnutls")
REPO = "https://repo.msys2.org/mingw"

# UCRT64 PE imports starting at libgnutls-30.dll, excluding Windows system DLLs.
# Each row lists version, binary SHA-256, DLLs and license files. Packages
# without installed licenses use the matching upstream archive from MSYS2.
PACKAGES = {
    "gnutls": ("3.8.14-4", "253051f0d139fe7f1e05e59abdc759a90d111838c3b1a8ed9280ac204f5119d1",
               "libgnutls-30.dll", "COPYING.LESSERv2 AUTHORS"),
    "brotli": ("1.2.1-2", "bbb3902c8d814bb32e8dee71859ec8742f74ed94ef3e8d2da23518caf329e168",
               "libbrotlicommon.dll libbrotlidec.dll libbrotlienc.dll", "LICENSE"),
    "gettext-runtime": ("1.0-1", "ba693dda4ac375af76ce481ff3a6e7481286546cc7dc6d56c7021dae34084157",
                        "libintl-8.dll", "intl/COPYING.LIB"),
    "gmp": ("6.3.0-3", "c9b9a57e997e450ce420adc8878aac8a5625b918f40eba399a38b0d2cbc5aa91",
            "libgmp-10.dll", "COPYING.LESSERv3 COPYINGv3 AUTHORS"),
    "leancrypto": ("1.9.1-1", "d47538da711595db411e2c218d913a61a43da3cfd95da3728c6aed0005ead648",
                   "libleancrypto-1.9.dll", "LICENSE.bsd LICENSE LICENSE.gplv2"),
    "libffi": ("3.8.3-1", "b34142533d04a900377450afd19f634a520cb2bd22d44ab42bdd6de4c35191f5",
               "libffi-8.dll", "LICENSE"),
    "libgcc": ("16.2.0-9", "26166b44c58f27b1425f58ef7d774dde170716cf1b2e4efd37e827a96e6fe8c7",
               "libgcc_s_seh-1.dll", "COPYING3 COPYING.RUNTIME"),
    "libiconv": ("1.19.1-1", "8a45dc317a285a036bddd79e01505d67b79e44ff49fc3f6e7177a5ea98d098cf",
                 "libiconv-2.dll", "COPYING.LIB"),
    "libidn2": ("2.3.8-5", "64d0be239a20c841919f5f3d085c77cb9c631e4ecbfcfb14ba7ca668b5026ebc",
                "libidn2-0.dll", "COPYING.LESSERv3 COPYING COPYING.unicode AUTHORS"),
    "libtasn1": ("4.21.0-2", "3aebc3458de49f6c8bc22aabcc9f8eddec643d8d01bd56f683aa1074b0998f6f",
                 "libtasn1-6.dll", "COPYING.LESSERv2"),
    "libunistring": ("1.5-1", "4e95c884bba699a77973645ea39a106708c68011e40d793088a72e58ebbc25f5",
                     "libunistring-5.dll", "LICENSE.LIB LICENSE"),
    "libwinpthread": ("14.0.0.r777.g38da246f8-2", "521ff237e112e56378d0a29457e88dabdccc1d8d1718d26cd813ab22e25ea875",
                      "libwinpthread-1.dll", "COPYING"),
    "nettle": ("4.0-1", "47b49f1723ef2c75ff3042b6e463910c47cdffa3342e175b6409fb9d630e64ed",
               "libnettle-9.dll libhogweed-7.dll", "COPYING.LESSERv3 COPYINGv3 AUTHORS"),
    "p11-kit": ("0.26.6-1", "837ec9421987bc663bcac1bdc6bb4d3250e1449bc5cc406cdb769d2a89d6df6f",
                "libp11-kit-0.dll", "COPYING AUTHORS"),
    "zlib": ("1.4-3", "6fdf77245cf360cb487e5494178092fc6108fdc6271f8c058af84cf679be9356",
             "libz-1.dll", "LICENSE"),
    "zstd": ("1.6.0-1", "d3595d9ea9f2f8dc40c497c7386a4a666479833d9b46cc3a4ea8b70cf524e0e5",
             "libzstd.dll", "LICENSE"),
}

# Redistribute the LGPL library sources, patches and recipes alongside the
# installer. Also retain p11-kit's source for its missing BSD license.
SOURCES = {
    "gnutls": "5529637ce41efa5e8a40b5426388b265e3510ed701c5dca038df5c1d98cf7c88",
    "gettext-runtime": "cca0d0c8f60353faccc5ad40405240014e4a7ccc8b1c6ca9f4626aef3097d26e",
    "gmp": "b6c3b65a1d7139fd143b1bc5dd210e59cf5ec8b846692a044732bddfcfe24770",
    "libiconv": "ed46bb1b524ad9bd9d843091bf7b18ab23e5cd21fef6de743c8c943bdc11dabe",
    "libidn2": "0d8c964fc0a203bd982070c736e0fad9ca53db409c95e215b907f8a384d2e3ec",
    "libtasn1": "05f997ad59b7416a575be33e7cd5b1a1d0d46b4cb2872fc1eb4ce5eaf92ec324",
    "libunistring": "fb3b29814966cc85ae2e44a4e66f59336d38fa597f3262de960d20e3984756ea",
    "nettle": "453187e86139bce3c5b94542cc709ead7f523f0fc33ce4cc2b8fe9d5a9719cdd",
    "p11-kit": "88422fd04de790924798e82133e56dc6731b29d785f4e694b7a086d50f7c6ae2",
}


def fetch(url, digest):
    path = CACHE / url.rsplit("/", 1)[1]
    if path.is_file() and hashlib.sha256(path.read_bytes()).hexdigest() == digest:
        return path
    temp = path.with_suffix(".part")
    subprocess.run(["curl", "-fsSL", "--proto", "=https", "--retry", "3", "-o", temp, url], check=True)
    if hashlib.sha256(temp.read_bytes()).hexdigest() != digest:
        raise SystemExit(f"SHA-256 mismatch: {url}")
    temp.replace(path)
    return path


def unpack(path):
    # Support Python versions whose tarfile predates Zstandard.
    cmd = ["zstd", "-dc"] if shutil.which("zstd") else [shutil.which("7zz") or "7z", "x", "-so"]
    return tarfile.open(fileobj=io.BytesIO(subprocess.check_output([*cmd, path])))


def license_text(package, name, version, documents, source):
    prefix = f"ucrt64/share/licenses/{name}/"
    files = documents.split()
    if prefix + files[0] in package.getnames():
        return b"\n\n".join(package.extractfile(prefix + f).read() for f in files)
    if source is None:
        raise SystemExit(f"No license or pinned source for {name}")
    upstream = f"{name}-{version.rsplit('-', 1)[0]}"
    with unpack(source) as recipe:
        archive = next(p for p in recipe.getnames() if p.endswith((upstream + ".tar.xz", upstream + ".tar.gz")))
        data = recipe.extractfile(archive).read()
    with tarfile.open(fileobj=io.BytesIO(data)) as tree:
        text = [tree.extractfile(f"{upstream}/{f}").read() for f in files]
        if name == "p11-kit":
            # COPYING has the BSD terms but omits the contributors' notices.
            copyrights = set()
            for member in tree:
                if member.isfile() and member.name.endswith((".c", ".h")) and member.name.startswith(
                    (upstream + "/common/", upstream + "/p11-kit/")
                ):
                    header = tree.extractfile(member).read().split(b"*/", 1)[0]
                    copyrights.update(line.strip(b" *") for line in header.splitlines() if b"Copyright (" in line)
            text.append(b"\n".join(sorted(copyrights)))
        return b"\n\n".join(text)


def stage(folder, sources):
    for name, (version, digest, libraries, documents) in PACKAGES.items():
        base = {"gettext-runtime": "gettext", "libgcc": "gcc", "libwinpthread": "winpthreads"}.get(name, name)
        url = f"{REPO}/ucrt64/mingw-w64-ucrt-x86_64-{name}-{version}-any.pkg.tar.zst"
        src = f"{REPO}/sources/mingw-w64-{base}-{version}.src.tar.zst"
        source = None
        if name in SOURCES:
            source = fetch(src, SOURCES[name])
            sources.writestr(zipfile.ZipInfo(source.name), source.read_bytes())
        with unpack(fetch(url, digest)) as package:
            # NSGo includes companion notices alongside the license text.
            license_file = folder / f"LICENSE-{name}"
            notice = folder / f"NOTICE-{name}"
            license_file.write_bytes(license_text(package, name, version, documents, source))
            notice.write_text(f"MSYS2 UCRT64 {name} {version}\n{url}\nSource and build recipe\n{src}\n", encoding="utf-8")
            for dll in libraries.split():
                path = folder / dll
                data = package.extractfile("ucrt64/bin/" + dll).read()
                path.write_bytes(data)
                print(f"    - name: {dll}\n      path: {path.as_posix()}")
                print(f'      sha256: "{hashlib.sha256(data).hexdigest()}"')
                print(f"      licenses: [{license_file.as_posix()}, {notice.as_posix()}]")


if __name__ == "__main__":
    destination = Path(sys.argv[1])
    destination.mkdir(parents=True)
    CACHE.mkdir(parents=True, exist_ok=True)
    with zipfile.ZipFile(destination / "sources.zip", "w") as bundle:
        stage(destination, bundle)
    (destination / "sources.zip").replace(CACHE / "sources.zip")
