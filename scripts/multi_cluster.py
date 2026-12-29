"""Manage a private loopback lab per policy. No MULTI_POLICY keeps the 9010 lab."""
import hashlib
import json
import os
from pathlib import Path
import secrets
import subprocess
import sys

import psycopg2

import services
import multi_db

POLICY = os.environ.get('MULTI_POLICY', '')
LABS = {
    '': ('m', 9010, 56833),
    'cost': ('mc', 9110, 56834),
    'speed': ('ms', 9210, 56835),
    'balanced': ('mb', 9310, 56836),
    'dual': ('md', 9410, 56837),
    'octa': ('mo', 9510, 56838),
    'dual2': ('md2', 9610, 56839),
    'octa2': ('mo2', 9710, 56840),
    'events': ('me', 9810, 56841),
    'pokoo': ('mpk',10010,56843),
    'koko': ('mko',10110,56844),
    'fusedcost': ('mf1',10210,56845),
    'fusedspeed': ('mf2',10310,56846),
    'fusedbalanced': ('mf3',10410,56847),
    'unified': ('mfu',10510,56848),
    'guardcost': ('mg1',10610,56849),
    'guardspeed': ('mg2',10710,56850),
    'guardbalanced': ('mg3',10810,56851),
    'guarddemo': ('mgd',10910,56852),
    'solo_cost': ('mi1',11010,56853),
    'solo_speed': ('mi2',11110,56854),
    'solo_balanced': ('mi3',11210,56855),
    'prev_cost': ('mj1',11310,56856),
    'prev_speed': ('mj2',11410,56857),
    'prev_balanced': ('mj3',11510,56858),
    'base_cost': ('ml1',11610,56859),
    'base_speed': ('ml2',11710,56860),
    'base_balanced': ('ml3',11810,56861),
    'next_cost': ('mn1',11910,56862),
    'next_speed': ('mn2',12010,56863),
    'next_balanced': ('mn3',12110,56864),
    'costdemo': ('mnd',12210,56865),
    'last_cost': ('mz1',12310,56866),
    'last_speed': ('mz2',12410,56867),
    'last_balanced': ('mz3',12510,56868),
    'events2': ('me2', 9910, 56842),
}
if POLICY not in LABS:
    raise SystemExit('unsupported MULTI_POLICY, allowed profiles: '+', '.join(filter(bool,LABS)))
LAB_DIR, BASE_PORT, MQ_PORT = LABS[POLICY]
MQ_NAME = 'relay31-multi-mq' + ('-' + POLICY if POLICY else '')
BASE = services.ROOT/'.run'/LAB_DIR
STATE = BASE/'.run'
PG_ROOT = services.ROOT/'.run'/'mpg' if POLICY else STATE
DEMO = POLICY in ('koko','unified','guarddemo','costdemo')
LONG_BENCH = POLICY.startswith(('base_', 'next_', 'last_'))
MIXED_BENCH = POLICY.startswith(('fused', 'guard', 'solo_', 'prev_', 'base_', 'next_', 'last_')) and not DEMO
MIXED_LAB = POLICY=='pokoo' or MIXED_BENCH
SHARE_PG = (MIXED_LAB or DEMO) and os.environ.get('RELAY_USE_EXISTING_LAB_PG')=='1'
BENCH_PG = (LONG_BENCH or POLICY=='costdemo') and os.environ.get('RELAY_USE_BENCH_PG')=='1'
if BENCH_PG: PG_ROOT=services.ROOT/'.run/b/.run'
elif SHARE_PG: PG_ROOT=services.ROOT/'.run/m/.run'
DBNAME = 'relay_'+POLICY if POLICY else 'postgres'
SOCKET = str(STATE/'manager.sock')
URL = f'http://127.0.0.1:{BASE_PORT}'
PRICES = [(BASE_PORT+1,8,3.5,55),(BASE_PORT+6,6,3.2,62),
          (BASE_PORT+7,10,4.1,50),(BASE_PORT+8,5,3.8,57)]
ADAPTIVE=MIXED_LAB or DEMO or POLICY in ('dual','octa','dual2','octa2','events','events2')
STRATEGY=(os.environ.get('MULTI_STRATEGY') or 'cost') if ADAPTIVE else POLICY
if MIXED_BENCH: STRATEGY=POLICY[5:]
if STRATEGY not in ('','balanced','cost','speed') or ADAPTIVE and not STRATEGY:
    raise SystemExit('unsupported MULTI_STRATEGY')
MAX_INFLIGHT=int(os.environ.get('MULTI_MAX_INFLIGHT','96'))
if not 1 <= MAX_INFLIGHT <= 10000:
    raise SystemExit('MULTI_MAX_INFLIGHT must be 1..10000')
if ADAPTIVE:
    PRICES=[(port,MAX_INFLIGHT,second,fixed) for port,_,second,fixed in PRICES[:1 if POLICY.startswith('dual') or POLICY.startswith('events') else 4]]
if MIXED_LAB:
    PRICES=[PRICES[0],(BASE_PORT+6,MAX_INFLIGHT,0.0,60)]
FIRST_POLL_MS = {'mock1':1600, 'mock2':3600, 'mock3':800, 'mock4':2400}
PORTS = {'mock'+str(i):row[0] for i,row in enumerate(PRICES,1)}
PORTS['balancer'] = BASE_PORT + 5
for role, offset in (('transfer',3), ('admin',2), ('api',0), ('worker',4)):
    for replica in (1,2):
        PORTS[role+str(replica)] = BASE_PORT + offset + 10*replica

if DEMO:
    PORTS={role:BASE_PORT+i for i,role in enumerate(('api','mock','admin','transfer','worker'))}
    PORTS={k:PORTS[k] for k in ('mock','transfer','admin','api','worker')}

def command(*args):
    return services.command(*args,endpoint=SOCKET)

def env():
    return dict(line.split('=',1) for line in (BASE/'.env').read_text().splitlines() if line.startswith('RELAY_'))

def connect():
    db=psycopg2.connect(host=str(PG_ROOT/'pgsocket'),port=58431,user='relay',dbname=DBNAME,
                          application_name='multi-auditor',options='-c search_path=relay,public,pg_catalog -c statement_timeout=20000')
    db.autocommit=True
    with db.cursor() as c:
        c.execute('show data_directory')
        if Path(c.fetchone()[0]).resolve()!=(PG_ROOT/'pg').resolve():
            raise RuntimeError('unexpected database')
    return db

def config():
    lab = json.loads((STATE/'lab.json').read_text())
    if lab.get('policy', '') != STRATEGY or bool(lab.get('adaptive'))!=ADAPTIVE or [s['port'] for s in lab['stations']] != [row[0] for row in PRICES]:
        raise RuntimeError('unexpected lab policy or station ports')
    return lab

def folder(site):
    return STATE/('station-'+str(site['port']))

class Multi(services.Manager):
    def __init__(self):
        super().__init__(BASE,PORTS,URL+'/')

    def role(self,name):
        return name.rstrip('0123456789')

    def environment(self,name):
        env = {k:v for k,v in os.environ.items() if k in ('PATH','HOME','TMPDIR','LANG','TZ')}
        env.update(RELAY_MULTI_LAB='1',RELAY_POLICY_DB=POLICY,RELAY_API_PORT=str(BASE_PORT),
                   RELAY_MOCK_PORT=str(BASE_PORT+1),RELAY_ADMIN_PORT=str(BASE_PORT+2),
                   RELAY_TRANSFER_PORT=str(BASE_PORT+3),RELAY_LISTEN_PORT=str(PORTS[name]),
                   RABBITMQ_URL=f'amqp://relay:relay-local-only@127.0.0.1:{MQ_PORT}/',
                   PGAPPNAME='multi-'+name)
        if BENCH_PG: env['RELAY_USE_BENCH_PG']='1'
        elif SHARE_PG: env['RELAY_USE_EXISTING_LAB_PG']='1'
        if DEMO:
            env.update(RELAY_MULTI_LAB='0',RELAY_POKOO_MOCK='1',RELAY_DISPATCH_POLICY=STRATEGY,RELAY_MAX_INFLIGHT=str(MAX_INFLIGHT))
        if self.role(name) == 'worker':
            env['RELAY_WORKER_ID'] = name
        if ADAPTIVE and self.role(name)=='mock':
            env['RELAY_MOCK_DURATION']='wall'
            if POLICY.startswith('events'): env['RELAY_MOCK_EVENTS']='1'
        elif POLICY and name in FIRST_POLL_MS:
            env['RELAY_MOCK_FIRST_POLL_MS'] = str(FIRST_POLL_MS[name])
        return env

    def handle(self,parts):
        if len(parts)==2 and parts[0]=='crash' and parts[1] in self.ports:
            name=parts[1]
            if self.alive(name):
                self.children[name].kill()
                self.children[name].wait(timeout=5)
            return self.status()
        return super().handle(parts)

def init(cluster):
    os.umask(0o077)
    subprocess.run([STATE/'bin/transfer','-migrate'],cwd=BASE,env=cluster.environment('transfer' if DEMO else 'transfer1'),check=True)
    if DEMO: return
    file=STATE/'lab.json'
    if not file.exists():
        tenants=[dict(name=f'T{i:02}',key=secrets.token_hex(32)) for i in range(1,9)]
        tenants[0]['key']=env()['RELAY_API_KEY']
        stations=[dict(code=f'STC-{i:02}',key=secrets.token_hex(32),port=p,limit=n,second=s,fixed=f)
                  for i,(p,n,s,f) in enumerate(PRICES,1)]
        if ADAPTIVE:
            for i,station in enumerate(stations,1):
                if MIXED_LAB and i==2:
                    station['code']='POK-02'
                    continue
                if POLICY.startswith('events'):station['events']=True
                station['extra']=[dict(alias=f'K-{i:02}-02',key=secrets.token_hex(32),
                    wallet='shared' if i%2 else 'dedicated')]
        with file.open('x') as fp:
            json.dump(dict(stations=stations,tenants=tenants,policy=STRATEGY,adaptive=ADAPTIVE),fp)
    lab=config()
    db=connect()
    with db.cursor() as c:
        c.execute('select count(*) from tenants')
        if c.fetchone()[0]==1:
            multi_db.seed(db,lab)
        c.execute('select name,encode(key_digest,\'hex\') from tenants t join api_keys k on k.tenant_id=t.id')
        if dict(c.fetchall())!={t['name']:hashlib.sha256(t['key'].encode()).hexdigest() for t in lab['tenants']}:
            raise RuntimeError('unexpected tenant bindings')
        for s in lab['stations']:
            directory=folder(s)
            directory.mkdir(exist_ok=True)
            # Materialize one independent upstream catalog at bootstrap. API keys
            # and prior receipts remain stable across both hard and soft restarts.
            c.execute("""select jsonb_agg(pc.entry order by pc.upstream_model)::text from provider_catalog pc
              join provider_credentials cr on cr.scope_id=pc.scope_id join accounts a on a.id=cr.account_id
              join channels ch on ch.id=a.channel_id where ch.code=%s and a.alias='K-'||right(ch.code,2)""",(s['code'],))
            catalog=c.fetchone()[0]
            required={'SEEDANCE_26_SECONDS':s['second'],'SEEDANCE_26_V3':s['fixed']}
            if s['code']=='POK-02':
                required={'KOKO-seedance-2.6':60,'KOKO-seedance-2.5-full':53,'KOKO-happywan-FLQZ-720p':55}
            if {e['model']:e['resolutionPrices']['720p'] for e in json.loads(catalog) if e['model'] in required}!=required:
                raise RuntimeError('station price mismatch')
            for name,data in [('station.json',json.dumps(s)),('catalog.json',catalog)]:
                path=directory/name
                if not path.exists():
                    path.write_text(data)
                elif json.loads(path.read_text())!=json.loads(data):
                    raise RuntimeError('existing station snapshot mismatch')
    db.close()

if __name__=='__main__':
    if sys.argv[1:]==['topology']:
        print(LAB_DIR, MQ_NAME, MQ_PORT)
    elif sys.argv[1:]==['run']:
        manager=Multi()
        init(manager)
        manager.run()
    else:
        print(json.dumps(command(*(sys.argv[1:] or ['status'])),indent=2))
