"""Optional macOS sampler. Only PIDs that the isolated Transfer has registered."""
from pathlib import Path
import ctypes as ct, json,time,sys,re,subprocess,os
BASE=Path(__file__).resolve().parents[1]/'.run/cp'
def sample():
    lib=ct.CDLL('/usr/lib/libproc.dylib')
    tb=(ct.c_uint32*2)()
    assert ct.CDLL(None).mach_timebase_info(ct.byref(tb))==0
    for file in (BASE/'.run').glob('cap_transfer_*.jsonl'):
        pid=int(file.stem.split('_')[-1])
        # proc_pid_rusage(RUSAGE_INFO_V2) uses mach absolute ticks.
        buf=(ct.c_uint64*20)()
        exe=ct.create_string_buffer(4096)
        if lib.proc_pidpath(pid,exe,4096)<=0 or Path(exe.value.decode()).resolve()!=BASE/'next/bin/transfer':continue
        if lib.proc_pid_rusage(pid,2,ct.byref(buf))==0:
            mult=tb[0]/tb[1]/1e9
            yield dict(pid=pid,at=time.time(),self_s=(buf[2]+buf[3])*mult,children_s=(buf[12]+buf[13])*mult,
                       timebase=list(tb),resident=buf[8],written=buf[19])
def host():
    out=dict(at=time.time(),monotonic=time.monotonic(),load=os.getloadavg()[0])
    try:
        val=subprocess.check_output(['sysctl','-n','vm.swapusage'],timeout=5,text=True)
        out['swap_mib']=float(re.search(r'used = *([0-9.]+)M',val)[1])
        lines=subprocess.check_output(['vm_stat'],timeout=5,text=True).splitlines()
        out['page_size']=int(re.search(r'page size of ([0-9]+)',lines[0])[1])
        for row in lines[1:]:
            label,_,n=row.partition(':')
            if label in ('Swapins','Swapouts','Pages free','Pages occupied by compressor'):
                out[label]=int(n.strip().strip('.'))
    except Exception:
        out['skipped']=True
    return out

if __name__=='__main__':
    assert sys.platform=='darwin' and all(re.fullmatch('[a-z][a-z0-9-]{1,26}',t) for t in sys.argv[1:])
    for name in sys.argv[1:]:
        path=BASE/'next/results'/name
        while not path.exists(): time.sleep(1)
        tick=0
        with (path/'children.jsonl').open('a',buffering=1) as output,(path/'host.jsonl').open('a',buffering=1) as metrics:
            while not (path/'audit.json').exists() and not (path/'s3.json').exists():
                for row in sample():
                    print(json.dumps(row),file=output)
                if tick%5==0:print(json.dumps(host()),file=metrics)
                tick+=1
                time.sleep(3)
