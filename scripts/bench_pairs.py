"""Warm, alternating before/after video admissions. No worker, external API or object I/O."""
import argparse
import concurrent.futures
import contextlib
import json
import os
import secrets
import statistics
import subprocess
import tempfile
import time
import urllib.request
from pathlib import Path

import psycopg2

ROOT=Path(__file__).resolve().parents[1]
class NoRedirect(urllib.request.HTTPRedirectHandler):
    def redirect_request(self,*args,**kwargs):
        return None

def connection():
    return urllib.request.build_opener(urllib.request.ProxyHandler({}), NoRedirect())

def stop(process):
    if process.poll() is None:
        process.terminate()
        try:
            process.wait(timeout=15)
        except subprocess.TimeoutExpired:
            process.kill()
            process.wait()

class Pair:
    def __init__(self, stack, local, binary, tools, base):
        self.base=f'http://127.0.0.1:{base}'
        self.tools=tools
        work=local/'.run'
        sock=work/'pgsocket'
        sock.mkdir(parents=True)
        self.env={k:v for k,v in os.environ.items() if k in ('HOME','PATH','TMPDIR','LANG')}
        self.env.update(RELAY_API_PORT=str(base),RELAY_MOCK_PORT=str(base+1),RELAY_ADMIN_PORT=str(base+2),
                        RELAY_TRANSFER_PORT=str(base+3))
        self.key=secrets.token_hex(32)
        (local/'.env').write_text(f'RELAY_API_KEY={self.key}\nRELAY_ADMIN_KEY={secrets.token_hex(32)}\nRELAY_MASTER_KEY={secrets.token_hex(32)}\n')
        def cmd(*args):
            subprocess.run(args,cwd=local,check=True,env=self.env,stdout=subprocess.DEVNULL)
        cmd('initdb','-D',work/'pg','--encoding=UTF8','--locale=C','-U','relay','-A','trust')
        cmd('pg_ctl','-D',work/'pg','-l',work/'pg.log','-o',f"-p 58431 -k '{sock}' -c listen_addresses='' -c max_connections=140 -c deadlock_timeout=250ms",'-w','start')
        stack.callback(cmd,'pg_ctl','-D',work/'pg','-m','fast','-w','stop')
        cmd(binary/'transfer','-migrate')
        self.db=psycopg2.connect(host=str(sock),port=58431,user='relay',dbname='postgres',options='-c search_path=relay,pg_catalog')
        self.db.autocommit=True
        stack.callback(self.db.close)
        workers=[]
        for index in (10,20,0):
            log=stack.enter_context((local/str(index)).open('ab'))
            args=[binary/'api'] if index else [tools/'balancer','-base',str(base),'-api-only']
            proc=subprocess.Popen(args,cwd=local,env=dict(self.env, RELAY_LISTEN_PORT=str(base+index)),stdout=log,stderr=log)
            stack.callback(stop,proc)
            workers.append(proc)
        for _ in range(100):
            if any(p.poll() is not None for p in workers):
                raise RuntimeError('API pair failed to start. Check loopback port availability.')
            try:
                with connection().open(f'http://127.0.0.1:{base+5}/healthz',timeout=1) as resp:
                    report=json.load(resp)
                if all(report[f'127.0.0.1:{base+i}']['ready'] for i in (10,20)):
                    return
            except (OSError,KeyError):
                pass
            time.sleep(.1)
        raise TimeoutError('test API pair not ready')

    def run(self,prefix,c):
        cmd=[self.tools/'load','-url',self.base,'-mode','submit','-n','100','-c',str(c),
             '-prefix',prefix,'-seconds','5']
        result=json.loads(subprocess.check_output(cmd,env=dict(self.env,RELAY_API_KEY=self.key)))
        assert result['ok']==result['unique_ids']==100 and not result['id_conflicts']
        with self.db.cursor() as cur:
            cur.execute("select id::text from tasks where starts_with(idem_key,%s) and status='queued'",(prefix+'-',))
            tasks=[x[0] for x in cur.fetchall()]
            cur.execute("select held_mu from wallets")
            assert len(tasks)==100 and cur.fetchone()[0]==250000000
        def cancel(ident):
            request=urllib.request.Request(self.base+'/v1/tasks/'+ident+'/cancel',data=b'{}',
                 headers={'Authorization':'Bearer '+self.key,'Content-Type':'application/json'})
            with connection().open(request,timeout=20) as resp:
                obj=json.load(resp)
            assert obj['status']=='canceled' and obj['held_mu']==obj['charged_mu']==0
        with concurrent.futures.ThreadPoolExecutor(max_workers=12) as clients:
            list(clients.map(cancel,tasks))
        with self.db.cursor() as cur:
            cur.execute("select available_mu,held_mu,(select outstanding from tenants) from wallets")
            assert cur.fetchone()==(1000000000,0,0)
        return result

    def audit(self):
        with self.db.cursor() as cur:
            cur.execute("""select count(*) filter(where status='canceled'),count(*),
            (select count(*) from wallet_drift),(select count(*) from admission_drift),
            (select count(*) from attempts),(select count(*) from wallet_entries where kind='capture'),
            (select count(*) from dispatch_queue) from tasks""")
            row=cur.fetchone()
            assert row[0]==row[1]==2500 and not any(row[2:6])
            return dict(canceled=row[0],queue=row[6],wallet_drift=row[2],admission_drift=row[3],attempts=row[4],captured=row[5])

def main():
    if not __debug__: raise RuntimeError('do not disable assertions')
    parser=argparse.ArgumentParser()
    parser.add_argument('before',type=Path)
    parser.add_argument('after',type=Path)
    parser.add_argument('output',type=Path)
    opts=parser.parse_args()
    tools=opts.after.resolve()
    samples=[]
    with contextlib.ExitStack() as stack:
        root=Path(stack.enter_context(tempfile.TemporaryDirectory(dir='/private/tmp',prefix='relay-pair.')))
        variants={'before':Pair(stack,root/'a',opts.before.resolve(),tools,9110),
                  'after':Pair(stack,root/'b',tools,tools,9210)}
        for instance in variants.values():
            instance.run('warmup',32)
        for i in range(8):
            for c in ([8,32,100] if i%2==0 else [100,32,8]):
                order=list(variants) if i%2==0 else list(reversed(variants))
                for name in order:
                    data=variants[name].run(f'pair-{i}-{c}',c)
                    samples.append(dict(engine=name,iteration=i,**data))
            print('finished pair round',i+1,flush=True)
        report={'samples':samples,'audit':{name:instance.audit() for name,instance in variants.items()}}
    for v in ('before','after'):
        for c in (8,32,100,None):
            rows=[r for r in samples if r['engine']==v and (c is None or r['c']==c)]
            print(v,c,'throughput',round(sum(r['ok'] for r in rows)/sum(r['elapsed_s'] for r in rows),2),
                  'median batch P95',round(statistics.median(r['p95_ms'] for r in rows),2))
    print(report['audit'])
    opts.output.write_text(json.dumps(report,ensure_ascii=False,indent=2)+'\n')

if __name__=='__main__':
    main()
