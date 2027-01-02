"""Stage a private host build without adding local addresses or keys to Git."""
from pathlib import Path
import argparse
import os
import shutil

p = argparse.ArgumentParser()
p.add_argument("source", type=Path)
p.add_argument("output", type=Path)
args = p.parse_args()
here = Path(__file__).resolve().parent
repo = here.parents[1]
source = args.source.resolve(strict=True)
dest = args.output.resolve()
# Ignored files are still in the public worktree and may be archived or
# force-added. Resolve junctions before creating or copying anything.
if (any(path.is_relative_to(repo) for path in
        (source, dest, Path(os.path.abspath(args.source)), Path(os.path.abspath(args.output))))
        or any((parent / ".git").exists() for parent in dest.parents)
        or not source.is_dir() or not dest.parent.is_dir() or dest.exists()):
    raise ValueError("Choose private sources and a new output directory outside Git worktrees")
dest.mkdir()
for f in source.iterdir():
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
                    upstream=await Group.TryExit(connectReq,scheduler.Adaptive).ConfigureAwait(false);
                if(upstream==null && !lend && atyp!=0x04 && useRelay) {""")

# A single slow connection is weak evidence of an exit's capacity. Give
# that exit one bounded opportunity to carry a second independent stream.
patch("Scheduler.cs", "internal long LastChosen;", "internal long LastChosen, LastExplore=-12000;")
patch("Scheduler.cs", "double Score(Exit e,bool lan,bool learn,long now) {",
      """static bool Explore(Exit e,long now) {
            return e.Active==1 && e.Pending==0 && e.Rx.Mbps<9*e.Weight &&
                now-e.LastExplore>=12000 && e.Capacity.Confidence(now)>0.1;
        }
        double Score(Exit e,bool lan,bool learn,long now) {""")
patch("Scheduler.cs", "if(!learn)return original;",
      """if(!learn)return original;
            if(Explore(e,now))return -0.25;""")
patch("Scheduler.cs","return ReserveExit(best,viaLan,download,now);",
      """if(learn && Explore(best,now))best.LastExplore=now;
                return ReserveExit(best,viaLan,download,now);""")

patch("Verify.cs", "static void ScheduleTests(){", """static void ScheduleTests(){
            foreach(bool adaptive in new[]{true,false}) {
                var slots=new GroupSlots();
                foreach(int extra in new[]{1,2,3,6}) {
                    var positions=new HashSet<int>();
                    for(int i=0;i<6;i++){
                        int count=0;
                        for(int j=0;j<5+extra;j++){
                            if(slots.Take(extra,5,adaptive,100*i+j)){
                                count++;
                                positions.Add(j);
                            }
                        }
                        Require(count==extra,"preserve shared connection share");
                        if(i==0 && adaptive)Require(positions.Contains(1),"early shared attempt");
                    }
                    if(adaptive && extra==1)Require(positions.Count==6,"rotate repeated download destinations");
                }
            }
            var explore=new BandwidthScheduler(null,true);
            var pair=Burst(explore,2,0);
            Feed(explore,pair,0,10,f=>f.Lan?4:34);
            var probe=explore.Reserve(true,false,null,10001);
            Require(probe.Lan,"try a second stream on underused exit");
            explore.Release(probe);
            Require(!explore.Reserve(true,false,null,10002).Lan,"do not repeat slow probe");""")

# Keepalives on a socket that once delivered a file must not reserve
# an exit indefinitely. Received has one writer, the downstream pump.
patch("Scheduler.cs","internal long LastSampleBytes;", """internal long LastSampleBytes;
            long windowEnd,windowBytes;
            internal long LastPayload=-10000;""")
patch("Scheduler.cs","Interlocked.Exchange(ref LastData,now);",
      """Interlocked.Exchange(ref LastData,now);
                if(now>=windowEnd){windowEnd=now+1600;windowBytes=0;}
                windowBytes+=count;
                if(windowBytes>=32768){
                    Interlocked.Exchange(ref LastPayload,now);
                    windowBytes=0;
                }""")
patch("Scheduler.cs","Interlocked.Read(ref f.Bytes)>=32768 && now-Interlocked.Read(ref f.LastData)<1600",
      "now-Interlocked.Read(ref f.LastPayload)<1600")
patch("Verify.cs","one.Received(1024,8100);",
      """one.Received(1024,8100);
            Require(meter.Snapshot(8100).Busy==0,"keepalive must not occupy an exit");""")
