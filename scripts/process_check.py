"""Local-only service isolation, independent restart and durable hand-off checks."""
from contextlib import contextmanager
import time
import subprocess
import sys

from check import call, uid, request, wait, root, u, upload
from services import command, PORTS

def overview():
    return call('/control/overview')

def order(task):
    return next(o for o in overview()['orders'] if o['id']==task['id'])

def current(task):
    return call('/v1/tasks/'+task['id'])

def expect(task,allowed,timeout=60):
    limit=time.monotonic()+timeout
    while time.monotonic()<limit:
        row=current(task)
        if row['status'] in allowed:return row
        assert row['status'] not in ('failed','canceled','succeeded'),row['status']
        time.sleep(.2)
    raise TimeoutError(task['id'])

def status():
    result=command("status")
    assert set(result)==set(PORTS)
    return result

@contextmanager
def paused(role):
    previous=status()
    assert previous[role]['ready']
    try:
        after=command("stop",role)
        assert not after[role]['ready']
        assert all(previous[key]==after[key] for key in previous if key!=role)
        yield
    finally:
        resumed=command("start",role)
        assert resumed[role]['ready'] and previous[role]['pid']!=resumed[role]['pid']

def main():
    assert call('/healthz')['mode']=='mock'
    assert all(row['ready'] for row in status().values())
    channel=overview()['channel']
    before=call('/v1/balance')
    assert channel['enabled'] and channel['active']==0 and before['held_mu']==0, 'Only run on an idle local stack'
    with paused('admin'):
        call('/control/overview',expected=(503,))
        assert call('/v1/balance')==before and len(call('/v1/models')['data'])==4
    print('PASS admin outage isolated, customer endpoints stay available')
    # Upload a known local fixture; never reuse a user's similarly named file.
    refs=[upload(root/'backend/testdata/3.jpg','image/jpeg')]
    body=request('seedance-2.6',10,'本地联调独立服务恢复',refs)
    key=uid()
    with paused('worker'):
        task=call('/v1/videos',body,key)
        assert current(task)['status']=='queued' and current(task)['held_mu']==5000000
        assert not order(task)['attempt_id']
        assert call('/v1/videos',body,key)['id']==task['id']
        with paused('api'):
            assert status()['admin']['ready'] and status()['transfer']['ready']
        assert current(task)['status']=='queued'
    print('PASS queued task and single hold survived API restart')
    expect(task,('processing','confirming'))
    for _ in range(80):
        original=order(task)
        if original['upstream_id']: break
        time.sleep(.05)
    assert original['upstream_id']
    with paused('transfer'):
        call('/v1/files',expected=(503,))
        waiting=expect(task,('transferring',))
        assert waiting['charged_mu']==0 and waiting['held_mu']==5000000 and not waiting['outputs']
        assert not overview()['channel']['active']
    done=wait(task)
    assert done['status']=='succeeded' and done['held_mu']==0 and done['charged_mu']==5000000
    final=order(task)
    assert original['attempt_id']==final['attempt_id'] and original['upstream_id']==final['upstream_id']
    assert call('/v1/videos',body,key)['id']==done['id']
    assert before['available_mu']-call('/v1/balance')['available_mu']==5000000
    with u.urlopen(done['outputs'][0]['url'],timeout=45) as r:
        assert r.read()==(root/'backend/testdata/mock.mp4').read_bytes()
    print('PASS transfer outage kept authorization, delivery resumed with same attempt, one charge')
    # Restart the worker after an uncertain receipt, keeping the other services online.
    run=[sys.executable,'-u',str(root/'scripts/restart_check.py')]
    subprocess.run(run+['prepare'],cwd=root,check=True)
    previous=status()
    restarted=command('restart','worker')
    assert previous['worker']['pid']!=restarted['worker']['pid']
    assert all(restarted[k]==previous[k] for k in previous if k!='worker')
    subprocess.run(run+['verify'],cwd=root,check=True)
    print('PASS four independent processes and provider continuity')

if __name__=='__main__':main()
