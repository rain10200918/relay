"""Serial local FFmpeg measurement, same complete 450 frames as the real inspector."""
from through_run import *
from concurrent.futures import ThreadPoolExecutor
import resource
def decode(_):
    t=time.monotonic()
    subprocess.run(['ffmpeg','-nostdin','-v','error','-xerror','-threads','2','-protocol_whitelist','file',
               '-i',str(WORK/'720p.mp4'),'-f','null','-'],check=True)
    return time.monotonic()-t
if __name__=='__main__':
    with serial():
        assert not (STATE/'manager.sock').exists()
        measurements=[]
        for n in (4,2,2,4):
            a=resource.getrusage(resource.RUSAGE_CHILDREN)
            start=time.monotonic()
            with ThreadPoolExecutor(n) as pool:times=list(pool.map(decode,range(16)))
            wall=time.monotonic()-start
            b=resource.getrusage(resource.RUSAGE_CHILDREN)
            measurements.append(dict(parallel=n,wall=wall,cpu=b.ru_utime-a.ru_utime+b.ru_stime-a.ru_stime,
                              qps=len(times)/wall,times=times))
            note(n,round(len(times)/wall,3),round(max(times),2))
        put(RESULT/'decode.json',measurements)
