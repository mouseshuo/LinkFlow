"""Build a standalone Android 8+ APK with Go, SDK 36, JDK 21 and NDK r29."""
import argparse
import hashlib
import os
from pathlib import Path
import platform
import shutil
import subprocess
import sys
import urllib.request
import zipfile

root = Path(__file__).resolve().parents[1]
os.chdir(root)
out = Path("build") / "android"
src = Path("android") / "app" / "src" / "main"
work = out / "stage"
sdk = Path(os.environ["ANDROID_HOME"])
jdk = Path(os.environ["JAVA_HOME"]) / "bin"
ndk = Path(os.environ.get("ANDROID_NDK_HOME", str(sdk / "ndk" / "29.0.14206865")))
win = sys.platform == "win32"
suffix = ".exe" if win else ""
tools = sdk / "build-tools" / "36.0.0"
api = sdk / "platforms" / "android-36" / "android.jar"
triple = {"Windows":"windows-x86_64", "Linux":"linux-x86_64", "Darwin":"darwin-x86_64"}[platform.system()]
bin_dir = ndk / "toolchains" / "llvm" / "prebuilt" / triple / "bin"
zxing_url = "https://repo.maven.apache.org/maven2/com/google/zxing/core/3.5.4/core-3.5.4.jar"
zxing_hash = "71de5d89341b5fcf5dd89da7f44e84d825d0e084cdf3ec77c9abe26b0f0ceb13"
abis = {"arm64-v8a": ("arm64", "aarch64"), "x86_64": ("amd64", "x86_64")}

def run(*args,env=None):
    subprocess.run([str(x) for x in args], check=True, env=env)

def java(*args):
    run(jdk/("java"+suffix), "-Duser.language=en", "-Dfile.encoding=UTF-8", *args)

def build_native():
    for abi,(arch,compiler) in abis.items():
        output=out/"lib"/abi/"liblinkflow.so"
        output.parent.mkdir(exist_ok=True,parents=True)
        cc=bin_dir/(compiler+"-linux-android26-clang"+(".cmd" if win else ""))
        env=dict(os.environ,GOOS="android",GOARCH=arch,CGO_ENABLED="1",
                 CC=str(cc),CGO_LDFLAGS="-Wl,-z,max-page-size=16384")
        run("go","build","-p","6","-buildvcs=false","-trimpath","-buildmode=c-shared",
            "-ldflags=-s -w","-o",output,".",env=env)

def files_to_zip(z,directory):
    for file in sorted(directory.rglob("*")):
        if file.is_file():
            z.write(file, file.relative_to(directory).as_posix())

def main():
    parser=argparse.ArgumentParser()
    parser.add_argument("--reuse-native",action="store_true",help="Only for iterating on Java code")
    parser.add_argument("--debug",action="store_true",help="Create a local test keystore")
    opt=parser.parse_args()
    out.mkdir(parents=True,exist_ok=True)
    if work.exists():
        if work.resolve().parent!=out.resolve() or work.is_symlink():
            raise RuntimeError("Unsafe build directory")
        shutil.rmtree(work)
    for d in ["gen","classes","dex"]:
        (work/d).mkdir(parents=True,exist_ok=True)
    core=out/"core-3.5.4.jar"
    if not core.exists():
        with urllib.request.urlopen(zxing_url,timeout=90) as f:
            core.write_bytes(f.read())
    if hashlib.sha256(core.read_bytes()).hexdigest()!=zxing_hash:
        raise RuntimeError("Unexpected ZXing checksum")
    if not opt.reuse_native:
        build_native()
    aapt=tools/("aapt2"+suffix)
    run(aapt,"compile","--dir",src/"res","-o",work/"res.zip")
    run(aapt,"link","-I",api,"--manifest",src/"AndroidManifest.xml",
        "--java",work/"gen","-o",work/"base.apk",work/"res.zip")
    java_sources=sorted((src/"java").rglob("*.java"))+sorted((work/"gen").rglob("*.java"))
    run(jdk/("javac"+suffix),"-J-Duser.language=en","-encoding","UTF-8","-source","11","-target","11",
        "-Xlint:-options","-classpath",os.pathsep.join([str(api),str(core)]),
        "-g:none","-d",work/"classes",*java_sources)
    with zipfile.ZipFile(work/"classes.jar","w") as z:
        files_to_zip(z,work/"classes")
    java("-cp",tools/"lib"/"d8.jar","com.android.tools.r8.D8","--min-api","26",
         "--release","--lib",api,"--output",work/"dex",work/"classes.jar",core)
    with zipfile.ZipFile(work/"base.apk","a") as apk:
        for name in ("LICENSE", "THIRD_PARTY_NOTICES.txt"):
            apk.write(name, "assets/" + name, compress_type=zipfile.ZIP_DEFLATED)
        files_to_zip(apk,work/"dex")
        for abi in abis:
            lib="lib/"+abi+"/liblinkflow.so"
            apk.write(out/lib,lib,compress_type=zipfile.ZIP_STORED)
    align=tools/("zipalign"+suffix)
    run(align,"-f","-P","16","4",work/"base.apk",work/"aligned.apk")
    if opt.debug:
        keystore=out/"debug.p12"
        alias="debug"
        os.environ["LINKFLOW_KEY_PASSWORD"]="android"
        if not keystore.exists():
            run(jdk/("keytool"+suffix),"-genkeypair","-keyalg","RSA","-keysize","2048",
                "-keystore",keystore,"-alias",alias,"-validity","2000","-dname","CN=Local Debug",
                "-storepass:env","LINKFLOW_KEY_PASSWORD")
    else:
        keystore=Path(os.environ["LINKFLOW_KEYSTORE"]).resolve()
        if root.resolve() in keystore.parents:
            raise ValueError("Store the signing key outside the repository")
        alias=os.environ.get("LINKFLOW_ALIAS","linkflow")
    apk=out/("LinkFlow-debug.apk" if opt.debug else "LinkFlow.apk")
    signer=tools/"lib"/"apksigner.jar"
    java("-jar",signer,"sign","--ks",keystore,"--ks-key-alias",alias,
         "--ks-pass","env:LINKFLOW_KEY_PASSWORD","--key-pass","env:LINKFLOW_KEY_PASSWORD",
         "--out",apk,work/"aligned.apk")
    java("-jar",signer,"verify","--verbose","--print-certs",apk)
    run(align,"-c","-P","16","4",apk)
    print("Ready",apk.name,hashlib.sha256(apk.read_bytes()).hexdigest())
if __name__=="__main__":
    main()
