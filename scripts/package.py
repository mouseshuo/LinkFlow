"""Build LinkFlow portable distributions from an explicit file list (Python 3.10+)."""
import argparse
import gzip
import hashlib
import os
from pathlib import Path
import shutil
import subprocess
import tarfile
import zipfile

ROOT = Path(__file__).resolve().parents[1]
BUILD = ROOT / "build"
OUT = ROOT / "dist"
TARGETS = {
    "windows-amd64": ("windows", "amd64", "LinkFlow-Windows-x64.zip"),
    "windows-arm64": ("windows", "arm64", "LinkFlow-Windows-arm64.zip"),
    "linux-amd64": ("linux", "amd64", "LinkFlow-Linux-x64.tar.gz"),
    "linux-arm64": ("linux", "arm64", "LinkFlow-Linux-arm64.tar.gz"),
    "openwrt-mipsle": ("linux", "mipsle", "LinkFlow-OpenWrt-mipsle.tar.gz"),
}
EXTRAS = {
    "macos": ("macos/LinkFlow-macOS-universal.zip", "LinkFlow-macOS-universal.zip"),
    "android": ("android/LinkFlow.apk", "LinkFlow-Android.apk"),
}
COMMON = ["LICENSE", "THIRD_PARTY_NOTICES.txt", "docs/quick-start.md",
          "docs/quick-start.en.md", "docs/network.md", "docs/mijia.md", "docs/build.md",
          "README.md", "SECURITY.md", "web/logo.svg", "browser-extension/README.md",
          "docs/images/connect.png", "docs/images/dashboard.png", "docs/images/dashboard-dark.png",
          "docs/images/download-sources.png", "docs/images/android-devices.png",
          "docs/images/android-download.png"]
EXTENSION = [
    "manifest.json", "background.js", "native.js", "policy.js", "popup.js",
    "transfers.js", "popup.css", "popup.html", "icon16.png", "icon32.png",
    "icon48.png", "icon128.png", "README.md",
]


def run(*args, env=None):
    subprocess.run(args, check=True, cwd=ROOT, env=env)


def resources(arch):
    path = ROOT / ("resource_windows_" + arch + ".syso")
    args = ["-arch", arch, "-ico", str(ROOT / "assets/LinkFlow.ico"), "-o", str(path)]
    program = os.environ.get("LINKFLOW_RSRC")
    if program:
        run(program, *args)
    else:
        run("go", "run", "github.com/akavel/rsrc@v0.10.2", *args)


def archive(dst, files):
    # Uniform metadata and no host-specific path names, logs or runtime settings.
    stage = BUILD / ("pack-" + dst.name)
    if dst.suffix == ".zip":
        with zipfile.ZipFile(stage, "w", zipfile.ZIP_DEFLATED, compresslevel=7) as z:
            for name, src in sorted(files.items()):
                info = zipfile.ZipInfo(name, (2026, 1, 1, 0, 0, 0))
                info.compress_type = zipfile.ZIP_DEFLATED
                info.create_system = 3
                info.external_attr = 0o100644 << 16
                z.writestr(info, src.read_bytes())
        with zipfile.ZipFile(stage) as z:
            if z.testzip() or set(z.namelist()) != set(files):
                raise RuntimeError("Zip verification failed")
    else:
        with stage.open("wb") as file, gzip.GzipFile(filename="", fileobj=file, mode="wb", mtime=0, compresslevel=7) as gz:
            with tarfile.open(mode="w", fileobj=gz, format=tarfile.USTAR_FORMAT) as tar:
                for name, src in sorted(files.items()):
                    info = tarfile.TarInfo(name)
                    info.size = src.stat().st_size
                    info.mode = 0o755 if name == "LinkFlow/linkflow" else 0o644
                    with src.open("rb") as f:
                        tar.addfile(info, f)
        with tarfile.open(stage) as tar:
            if set(tar.getnames()) != set(files) or tar.getmember("LinkFlow/linkflow").mode != 0o755:
                raise RuntimeError("Tar verification failed")
    stage.replace(dst)


def build(target):
    system, arch, name = TARGETS[target]
    env = dict(os.environ, GOOS=system, GOARCH=arch, CGO_ENABLED="0", GOMIPS="softfloat")
    dest = BUILD / target
    dest.mkdir(exist_ok=True)
    files = {"LinkFlow/" + p: ROOT / p for p in COMMON}
    if system == "windows":
        resources(arch)
        executables = ["LinkFlow.exe", "linkflow-cli.exe"]
    else:
        executables = ["linkflow"]
    for exe in executables:
        flags = "-s -w" + (" -H=windowsgui" if exe == "LinkFlow.exe" else "")
        run("go", "build", "-buildvcs=false", "-trimpath", "-ldflags=" + flags,
            "-o", str(dest / exe), ".", env=env)
        files["LinkFlow/" + exe] = dest / exe
    archive(OUT / name, files)
    return name


def check_extra(key):
    relative, name = EXTRAS[key]
    src = BUILD / relative
    required = {
        "macos": {"LinkFlow.app/Contents/MacOS/LinkFlow", "LinkFlow.app/Contents/MacOS/LinkFlowCore",
                  "LinkFlow.app/Contents/Resources/THIRD_PARTY_NOTICES.txt"},
        "android": {"AndroidManifest.xml", "classes.dex", "lib/arm64-v8a/liblinkflow.so",
                    "lib/x86_64/liblinkflow.so", "assets/THIRD_PARTY_NOTICES.txt"},
    }
    with zipfile.ZipFile(src) as z:
        if z.testzip() or required[key] - set(z.namelist()):
            raise RuntimeError("Missing or incomplete " + key + " build")
    shutil.copyfile(src, OUT / name)
    return name


def main():
    p = argparse.ArgumentParser()
    p.add_argument("--target", choices=TARGETS, action="append", help="Can be repeated. Default is all Go targets.")
    p.add_argument("--complete", action="store_true", help="Include separately built macOS and signed Android artifacts.")
    args = p.parse_args()
    if args.complete and args.target:
        p.error("--complete requires the full target set")
    for d in (BUILD, OUT):
        d.mkdir(exist_ok=True)
        if d.resolve().parent != ROOT or d.is_symlink():
            raise ValueError("Builds must remain inside the project")
    products = [build(k) for k in (args.target or TARGETS)]
    ext = "LinkFlow-Browser-Extension.zip"
    package = {"browser-extension/" + p: ROOT / "browser-extension" / p for p in EXTENSION}
    package["LICENSE"] = ROOT / "LICENSE"
    archive(OUT / ext, package)
    products.append(ext)
    if args.complete:
        products.extend(check_extra(k) for k in EXTRAS)
    lines = []
    for name in sorted(set(products)):
        sha = hashlib.sha256((OUT / name).read_bytes()).hexdigest()
        print(sha, name, flush=True)
        lines.append(sha + "  " + name + "\n")
    (OUT / "SHA256SUMS.txt").write_text("".join(lines), encoding="ascii", newline="\n")


if __name__ == "__main__":
    main()
