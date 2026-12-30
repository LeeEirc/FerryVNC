"""Stage Homebrew's arm64 GnuTLS dependency tree for NSGo to sign with the app."""
import hashlib
import os
from pathlib import Path
import re
import shutil
import subprocess
import sys
import tempfile
import zipfile


def output(*args):
    return subprocess.check_output(args, text=True).strip()


def libraries(root, cellar):
    # Keep the ABI names referenced by each load command, not the full
    # versioned filenames at the other end of Homebrew's symlinks.
    pending = [root]
    seen = {}
    while pending:
        path = pending.pop()
        source = path.resolve(strict=True)
        if path.name in seen:
            if source != seen[path.name]:
                raise SystemExit(f"Conflicting Homebrew libraries: {path.name}")
            continue
        seen[path.name] = source
        name, version, *_ = source.relative_to(cellar).parts
        keg = cellar / name / version
        changes = []
        # otool prints the filename and then LC_ID_DYLIB before dependencies.
        for line in output("otool", "-arch", "arm64", "-L", source).splitlines()[2:]:
            ref = line.strip().split(" (compatibility version")[0]
            if ref.startswith(("/usr/lib/", "/System/Library/")):
                continue
            dep = Path(ref.replace("@loader_path/", str(source.parent) + "/"))
            if not dep.is_absolute() or dep.suffix != ".dylib":
                raise SystemExit(f"Unresolved Mach-O dependency in {path.name}: {ref}")
            changes.extend(["-change", ref, "@loader_path/" + dep.name])
            pending.append(dep)
        yield path.name, source, keg, changes


def notices(keg, folder):
    formula = keg.parent.name
    dest = folder / formula
    dest.mkdir(exist_ok=True)
    # The command-line tools and shared libraries can have different terms.
    # These kegs do not always ship the LGPL 2.1 text; FFmpeg ships it.
    texts = sorted(p for p in keg.iterdir() if p.is_file() and p.name.startswith(
        ("COPYING", "LICENSE", "LICENCE", "COPYRIGHT")))
    if not texts:
        raise SystemExit(f"No license in {keg}")
    if formula in ("gnutls", "libtasn1", "gettext"):
        if formula == "gettext":
            texts = []  # Only libintl, not the gettext executables.
        texts.append(Path("build/ffmpeg/macos_arm64/COPYING.LGPLv2.1"))
    if (keg / "AUTHORS").is_file():
        texts.append(keg / "AUTHORS")
    if formula == "p11-kit":
        # COPYING lists the BSD conditions but omits the copyright holders.
        texts.append(keg / "include/p11-kit-1/p11-kit/p11-kit.h")
    notice = dest / "LICENSE"
    with notice.open("wb") as f:
        f.write(f"Homebrew {formula} {keg.name}, bundled for GnuTLS.\n".encode())
        for path in texts:
            content = path.read_bytes()
            if path.suffix == ".h":
                content = content.split(b"*/", 1)[0] + b"*/"
            f.write(b"\n" + content + b"\n")
    return notice


def sources(kegs):
    # Use the exact recipes shipped inside the selected Homebrew bottles.
    # A later 'brew fetch' could return a different revision or version.
    with tempfile.TemporaryDirectory(dir="build") as tmp, zipfile.ZipFile(
            "build/macos-gnutls-sources.zip", "w") as bundle:
        bundle.write("scripts/macos-gnutls.py")
        for keg in sorted(kegs):
            name = keg.parent.name
            recipe = keg / ".brew" / (name + ".rb")
            text = recipe.read_text()
            urls = re.findall(r'^  (?:url|mirror) "(https://[^"]+)"', text, re.M)
            digest = re.search(r'^  sha256 "([0-9a-f]{64})"', text, re.M)
            if not urls or not digest:
                raise SystemExit(f"Missing source URL or checksum for {recipe}")
            bundle.write(recipe, f"{name}/{recipe.name}")
            source = Path(tmp) / urls[0].rsplit("/", 1)[1]
            for url in urls:
                result = subprocess.run(["curl", "-fsSL", "--proto", "=https",
                                         "--retry", "2", "-o", source, url])
                if not result.returncode and hashlib.sha256(source.read_bytes()).hexdigest() == digest[1]:
                    bundle.write(source, f"{name}/{source.name}")
                    break
            else:
                raise SystemExit(f"Cannot obtain matching source for {recipe}")


def stage(folder):
    if not shutil.which("brew"):
        raise SystemExit("macOS packaging needs Homebrew and 'brew install gnutls'")
    prefix = Path(output("brew", "--prefix"))
    root = prefix / "opt/gnutls/lib/libgnutls.30.dylib"
    if not root.is_file():
        raise SystemExit("Install the arm64 GnuTLS runtime with 'brew install gnutls'")
    folder.mkdir()
    kegs = set()
    for name, src, keg, changes in libraries(root, (prefix / "Cellar").resolve()):
        kegs.add(keg)
        dest = folder / name
        shutil.copyfile(src, dest)
        # Re-sign only the staged copies. Even an unsigned Apple silicon
        # build needs a valid ad-hoc signature after rewriting load commands.
        subprocess.run(["install_name_tool", "-id", "@loader_path/" + name, *changes, dest], check=True)
        subprocess.run(["codesign", "--force", "--sign", "-", dest], check=True)
        digest = hashlib.sha256(dest.read_bytes()).hexdigest()
        print(f"    - name: {name}\n      path: {dest}\n      sha256: \"{digest}\"")
        print(f"      licenses: [{notices(keg, folder)}]")
    if os.environ.get("FERRY_MACOS_GNUTLS_SOURCES") == "1":
        sources(kegs)


if __name__ == "__main__":
    stage(Path(sys.argv[1]))
