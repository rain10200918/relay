"""Verify the four Redis permit windows from private AOF. Export only pseudonymous permit rows."""
from collections import defaultdict,deque
from pathlib import Path
import csv,gzip,hashlib,json,re,sys

def stream(file):
    with file.open('rb') as f:
        while line:=f.readline():
            if line.startswith(b'#'):continue
            if not line.startswith(b'*'):raise ValueError("incomplete Redis transaction")
            fields=[]
            for _ in range(int(line[1:])):
                size=f.readline()
                if not size.startswith(b'$'):raise ValueError('bad Redis record')
                n=int(size[1:])
                if n<0 or n>1024:raise ValueError('unexpected AOF argument')
                fields.append(f.read(n).decode())
                if f.read(2)!=b'\r\n':raise ValueError('incomplete AOF payload')
            yield fields

def permits(source):
    headers=['scope','key','task','us']
    open_rows={}
    files=sorted(source.glob('*.incr.aof'),key=lambda x:int(x.name.split('.')[-3]))
    if not files or any(int(p.name.split('.')[-3]) != i for i,p in enumerate(files,1)):
        raise ValueError('incomplete history, check AOF compaction')
    for file in files:
        for args in stream(file):
            if args[0].lower()!='zadd':continue
            _,name,score,permit=args
            fields=name.split(':')
            if fields[0]!='relay':raise ValueError('unexpected namespace')
            stamp=int(score)
            scope=fields[1]
            lane=open_rows.setdefault(permit,dict(scope=scope,us=stamp,seen=set()))
            assert lane['scope']==scope and lane['us']==stamp
            if len(fields)==3:
                assert fields[2]=='minute'
                lane['seen'].add('account')
            else:
                assert lane.setdefault('key',fields[2])==fields[2]
                lane['seen'].add(fields[3])
                if fields[3]=='task':lane['task']=fields[4]
            if len(lane['seen'])==4:
                assert lane['seen']=={'account','minute','second','task'}
                yield [hashlib.sha256(lane[k].encode()).hexdigest()[:20] for k in headers[:3]]+[stamp]
                del open_rows[permit]
    assert not open_rows

def verify(folder):
    times=defaultdict(deque)
    highest=[0]*4
    n=0
    gap=None
    prev={}
    v=0
    with gzip.open(folder/'permits.csv.gz','rt',newline='') as f:
        for row in csv.DictReader(f):
            stamp=int(row['us'])
            n+=1
            scope=row['scope']
            key=(scope,row['key'])
            job=key+(row['task'],)
            if job in prev:
                delta=stamp-prev[job]
                gap=delta if gap is None else min(delta,gap)
            prev[job]=stamp
            for i,(who,span,limit) in enumerate([(scope,60,120),(key,60,60),(key,1,10),(job,5,1)]):
                q=times[i,who]
                while q and q[0]<=stamp-span*1000000:q.popleft()
                if q and stamp<q[-1]:raise ValueError('clock rollback')
                q.append(stamp)
                highest[i]=max(highest[i],len(q))
                v+=len(q)>limit
    return dict(rows=n,account_60s=highest[0],key_60s=highest[1],key_1s=highest[2],same_job_5s=highest[3],
        shortest_gap_s=None if gap is None else gap/1e6,violations=v)
def export(state,folder):
    with gzip.open(folder/'permits.csv.gz','wt',newline='') as out:
        writer=csv.writer(out)
        writer.writerow(['scope','key','task','us'])
        writer.writerows(permits(state/'redis/appendonlydir'))
    r=verify(folder)
    (folder/'limits.json').write_text(json.dumps(r,indent=1)+'\n')
    assert not r['violations']
    return r
if __name__=='__main__':
    for arg in sys.argv[1:]:
        folder=Path(arg)
        report=verify(folder)
        print(folder,report)
        assert report==json.loads((folder/'limits.json').read_text()) and not report['violations']

