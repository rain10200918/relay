"""Drain a stopped, identified run after a monitor failure. Never re-drive HTTP."""
from through_run import *
import through_close

def resume(tag):
    require_stack()
    f=RESULT/tag
    run=read(f/'run.json')
    assert not (STATE/'manager.sock').exists() and (STATE/'lab.json').exists()
    for name in ['worker','api','admin','transfer','starcreate','capramp']:
        assert run['binaries'][name]==digest(BIN/name)
    halted=f/'interruption.json'
    last=read(halted)['stage'] if halted.exists() else run['steps'][-1][0]
    summary=read(f/last/'http/summary.json')
    assert summary['interrupted']==halted.exists() and summary['prefix']==tag+'-'+last
    assert not (f/'s3.json').exists()
    with contextlib.closing(db()) as c:
        assert one(c,"select bool_and(starts_with(idem_key,%s)) same from tasks",(tag+'-',))['same']
        put(f/'before-restart.json',dict(at=time.time(),stats=metrics(c)))
    os.environ['CAP_NEXT_PREFIX']='relay-next-'+tag
    try:
        boot(tag,run['boot'])
        assert rclient().config_set('auto-aof-rewrite-percentage',0)
        m=Rolling(tag)
        m.thread.start()
        with contextlib.closing(db()) as c,(f/'resume.jsonl').open('a',buffering=1) as fp:
            query(c,'set statement_timeout=30000')
            for tick in range(500):
                if m.error:raise m.error
                stats=metrics(c)
                print(json.dumps(dict(at=time.time(),**stats)),file=fp)
                if not stats['outstanding'] and not stats['outbox'] and not stats['inflight'] and not stats['transferring']:break
                time.sleep(5)
            else:raise TimeoutError()
        m.__exit__(None,None,None)
    finally:
        stop()
    archive(tag)
    through_close.close(tag)
if __name__=='__main__':
    with serial():resume(sys.argv[1])
