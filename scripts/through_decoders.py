"""Serial ABBA trial including ffprobe, ffmpeg and the real, unmodified input."""
from through_run import *
from concurrent.futures import ThreadPoolExecutor
import resource

def measure(cfg):
    start=time.monotonic()
    aset=['ffprobe','-v','error','-protocol_whitelist','file','-show_entries',
          'stream=codec_type,width,height:format=duration','-of','json',str(WORK/'720p.mp4')]
    res=json.loads(subprocess.check_output(aset,timeout=20))
    assert res['streams'][0]['width']==1280 and res['format']['duration']=='15.000000'
    flags=['-filter_threads','1','-filter_complex_threads','1'] if cfg[2] else []
    out=['-threads','1'] if cfg[2] else []
    args=['ffmpeg','-nostdin','-v','error','-xerror',*flags,'-threads',str(cfg[1]),
          '-protocol_whitelist','file','-i',str(WORK/'720p.mp4'),*out,'-f','null','-']
    subprocess.run(args,check=True,timeout=20)
    return time.monotonic()-start

if __name__=='__main__':
    with serial():
        assert not (STATE/'manager.sock').exists() and not (RESULT/'decoders.json').exists()
        assert digest(WORK/'720p.mp4')==read(WORK/'media.json')['sha256']
        jobs=[(2,2,False),(3,2,True),(4,1,True),(4,2,True)]
        records=[]
        for cfg in jobs+jobs[::-1]:
            old=resource.getrusage(resource.RUSAGE_CHILDREN)
            start=time.monotonic()
            with ThreadPoolExecutor(cfg[0]) as pool:times=list(pool.map(measure,[cfg]*24))
            wall=time.monotonic()-start
            new=resource.getrusage(resource.RUSAGE_CHILDREN)
            cpu=new.ru_stime+new.ru_utime-old.ru_stime-old.ru_utime
            records.append(dict(slots=cfg[0],threads=cfg[1],bounded=cfg[2],wall=wall,cpu=cpu,
                                qps=len(times)/wall,times=times,load=os.getloadavg()[0]))
            note(cfg,round(len(times)/wall,3),round(cpu/len(times),3),round(max(times),2))
        put(RESULT/'decoders.json',records)
