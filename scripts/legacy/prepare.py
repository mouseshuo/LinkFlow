"""Stage a private host build without adding local addresses or keys to Git."""
from pathlib import Path
import argparse
import shutil

p = argparse.ArgumentParser()
p.add_argument("source", type=Path)
p.add_argument("output", type=Path)
args = p.parse_args()
here = Path(__file__).resolve().parent
dest = args.output.resolve()
if dest.parent != (here.parents[1] / "build").resolve() or dest.exists():
    raise ValueError("Choose a new private build directory under build/")
dest.mkdir()
for f in args.source.iterdir():
    if f.suffix in {".cs", ".xaml", ".manifest"} or f.name == "build.ps1":
        shutil.copyfile(f, dest / f.name)
shutil.copyfile(here / "GroupPool.cs", dest / "GroupPool.cs")

def patch(file, old, new):
    path = dest / file
    text = path.read_text(encoding="utf-8-sig")
    if text.count(old) != 1:
        raise ValueError("Incompatible host source: " + file)
    path.write_text(text.replace(old, new), encoding="utf-8-sig")

patch("build.ps1", "'LinkHub.cs',", "'LinkHub.cs','GroupPool.cs',")
patch("LinkHub.cs", 'if(id=="console"){', '''if(id=="console"){
                            if(bind=="127.0.0.1" && (op=="group" || op=="group-open")){
                                await GroupRequest(client,tls,v,deadline).ConfigureAwait(false);
                                return;
                            }''')
patch("Relay.cs", "internal volatile bool RemoteTarget;",
      "internal readonly GroupPool Group=new GroupPool();\n        internal volatile bool RemoteTarget;")
patch("Relay.cs", "channel==null && RemoteTarget && useRelay",
      "channel==null && (RemoteTarget || Group.Lending) && useRelay")
patch("Relay.cs", "if(!lend && atyp!=0x04 && useRelay) {",
      """if(!lend && download && !diagnostic && useRelay)
                    upstream=await Group.TryExit(connectReq).ConfigureAwait(false);
                if(upstream==null && !lend && atyp!=0x04 && useRelay) {""")
