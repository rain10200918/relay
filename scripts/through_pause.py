"""Serial scheduler-stall reproduction. Only suspend our own child process."""
import signal
from cap_cases import *

def stall(start,p,path):
    time.sleep(2.10)
    assert p.poll() is None
    a=time.monotonic()
    p.send_signal(signal.SIGSTOP)
    try:
        time.sleep(.75)
    finally:
        p.send_signal(signal.SIGCONT)
    put(path/'pause.json',dict(offset=a-start,seconds=time.monotonic()-a))

if __name__=='__main__':
    assert os.getenv('CAP_NEXT')=='1'
    tag=sys.argv[1]
    assert re.fullmatch('pause[0-9]+',tag)
    with serial():
        os.environ['CAP_NEXT_PREFIX']='relay-next-'+tag
        boot(tag,'--accounts 3 --mixed --tenants 50 --workers 1 --transfer 2 --admin 1 --api 2 --wall')
        try:
            rclient().config_set('auto-aof-rewrite-percentage',0)
            for mode in ['strict','paced']:
                go(tag+'/'+mode,'-create 4 -duration 10s -wall 30 -faults mixed -max-lag '+('0' if mode=='strict' else '2s'),2,mode=='paced',2,160,stall)
        finally:
            stop()
        archive(tag)
