// Adapter for the optional Windows host. Never expose the console or a
// generic TCP forwarder to a member. All control requests arrive on the
// existing authenticated TLS console, on loopback only.
using System;
using System.IO;
using System.Linq;
using System.Net;
using System.Net.Sockets;
using System.Security.Cryptography;
using System.Text;
using System.Threading;
using System.Threading.Tasks;

namespace ShuoNet {
    internal sealed partial class LinkHub {
        async Task GroupRequest(TcpClient client, Stream tls, string[] v, Timer deadline) {
            var current = mux;
            if (current == null || !current.UseRelay) return;
            if (v[3] == "group" && v.Length == 9) {
                if (current.Group.Update(v)) await Reply(tls, "ok").ConfigureAwait(false);
                return;
            }
            int port;
            IPAddress ip;
            if (v[3] != "group-open" || v.Length != 7 ||
                !current.Group.Accepts(v[4]) || targets.Lending(Now) ||
                !Int32.TryParse(v[6], out port) || !WebPort(port) ||
                !IPAddress.TryParse(v[5], out ip) || !Public(ip) || ip.ToString()!=v[5] ||
                !dials.Wait(0)) return;
            try {
                byte[] request = {5,1,0,1,0,0,0,0,(byte)(port>>8),(byte)port};
                Buffer.BlockCopy(ip.GetAddressBytes(),0,request,4,4);
                lock(sync) {
                    if (disposed || mux != current || !current.UseRelay) return;
                    active.Add(client);
                }
                deadline.Change(Timeout.Infinite,Timeout.Infinite);
                await current.ServePeerAsync(client,tls,request,false).ConfigureAwait(false);
            } finally { lock(sync) active.Remove(client); dials.Release(); }
        }
    }

    // Short leases ensure that exiting the desktop app restores the original
    // schedule, even after a crash. The per-launch secret never goes to a peer.
    internal sealed class GroupPool {
        sealed class Lease {
            internal int Port, Count, Base;
            internal bool Lend;
            internal string Secret;
            internal long Expires;
        }
        readonly System.Diagnostics.Stopwatch clock = System.Diagnostics.Stopwatch.StartNew();
        volatile Lease current;
        int serial;
        internal bool Update(string[] v) {
            int port, count, baseline;
            if (!Int32.TryParse(v[4],out port) || port<1024 || port>65535 ||
                !System.Text.RegularExpressions.Regex.IsMatch(v[5],@"\A[A-F0-9]{64}\z") ||
                !Int32.TryParse(v[6],out count) || count<0 || count>32 ||
                !Int32.TryParse(v[7],out baseline) || baseline<1 || baseline>64 ||
                (v[8]!="0" && v[8]!="1")) return false;
            current=new Lease { Port=port, Count=count, Base=baseline, Secret=v[5],
                Lend=v[8]=="1", Expires=clock.ElapsedMilliseconds+10000 };
            return true;
        }
        internal bool Lending {
            get { var l=current; return l!=null && l.Lend && l.Expires>clock.ElapsedMilliseconds; }
        }
        internal bool Accepts(string secret) {
            var l=current;
            return l!=null && l.Lend && l.Expires>clock.ElapsedMilliseconds && LinkHub.TokenOk(secret,l.Secret);
        }
        static async Task<byte[]> Read(Stream s, int count) {
            var bytes=new byte[count];
            for(int offset=0;offset<count;) {
                int n=await s.ReadAsync(bytes,offset,count-offset).ConfigureAwait(false);
                if(n<=0)throw new EndOfStreamException();
                offset+=n;
            }
            return bytes;
        }
        // Only eligible public web downloads enter the new exit set. No
        // application payload is sent until the exit has accepted the socket.
        internal async Task<Socket> TryExit(byte[] req) {
            var l=current;
            if(l==null || l.Count==0 || l.Expires<=clock.ElapsedMilliseconds ||
               req.Length!=10 || req[3]!=1 || !LinkHub.WebPort(req[8]*256+req[9]) ||
               !LinkHub.Public(new IPAddress(new byte[]{req[4],req[5],req[6],req[7]})))return null;
            int slot=(Interlocked.Increment(ref serial)&Int32.MaxValue)%(l.Count+l.Base);
            if(slot>=l.Count)return null;
            var up=new Socket(AddressFamily.InterNetwork,SocketType.Stream,ProtocolType.Tcp);
            bool keep=false;
            try {
                using(var timer=new Timer(_=>{try{up.Close();}catch{}},null,6500,Timeout.Infinite)) {
                    up.NoDelay=true;
                    var ep=new IPEndPoint(IPAddress.Loopback,l.Port);
                    await Task.Factory.FromAsync(up.BeginConnect,up.EndConnect,ep,null).ConfigureAwait(false);
                    using(var io=new NetworkStream(up,false))
                    using(var mac=new HMACSHA256(Encoding.ASCII.GetBytes(l.Secret))){
                        var nonce=new byte[32];
                        using(var rng=RandomNumberGenerator.Create())rng.GetBytes(nonce);
                        await io.WriteAsync(nonce,0,32).ConfigureAwait(false);
                        byte[] answer=await Read(io,64).ConfigureAwait(false);
                        var challenge=nonce.Concat(answer.Take(32)).ToArray();
                        if(!mac.ComputeHash(challenge).SequenceEqual(answer.Skip(32)))return null;
                        var proof=mac.ComputeHash(challenge.Concat(req).ToArray());
                        var packet=req.Concat(proof).ToArray();
                        await io.WriteAsync(packet,0,packet.Length).ConfigureAwait(false);
                        if((await Read(io,1).ConfigureAwait(false))[0]!=1)return null;
                    }
                    timer.Change(Timeout.Infinite,Timeout.Infinite);
                    keep=true;
                    return up;
                }
            }catch(Exception){return null;}
            finally { if(!keep)up.Close(); }
        }
    }
}
