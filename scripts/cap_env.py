"""Local capacity bench. Fixed private DB, sockets, mock-only addresses and throwaway keys.

Prepare a dedicated PostgreSQL database relay_cap as relay, Redis at
.run/cp/.run/redis/redis.sock and RabbitMQ on 127.0.0.1:56890 before run.
CAP_PG_TCP=1 selects 127.0.0.1:58439 with .run/cp/pgpass or PGPASSWORD.
Otherwise use .run/cp/pgsocket:58431. Never reads the project .env.
"""
import argparse
import fcntl
import hashlib
import json
import os
from pathlib import Path
import secrets
import socket
import subprocess
import tempfile
import time

import psycopg2
from psycopg2.extras import Json

import multi_db
import services

ROOT = services.ROOT
BASE = ROOT / '.run/cp'
STATE = BASE / '.run'
BIN = BASE / ('next/bin' if os.getenv('CAP_NEXT')=='1' else 'bin')
SOCKET = str(STATE / 'manager.sock')
LAB = STATE / 'lab.json'
BASE_PORT = 12610
URL = f'http://127.0.0.1:{BASE_PORT}'
MQ_PORT = 56890
DBNAME = 'relay_cap'


def checked_replace(s, old, new):
    if s.count(old) != 1:
        raise RuntimeError(f'unsupported local test binary, expected one occurrence of {old[:60]!r}')
    return s.replace(old, new)


def build(source):
    source = source.resolve()
    if not (source / 'go.mod').is_file():
        raise RuntimeError('pass --backend pointing to the Go module')
    env = {k:v for k,v in os.environ.items() if k in ('HOME','PATH','LANG','TMPDIR','TZ','GOCACHE','GOMODCACHE','GOPATH')}
    if (ROOT/'.run/go/bin/go').exists():
        env.update(PATH=f"{ROOT}/.run/go/bin:"+env['PATH'],GOCACHE=str(ROOT/'.run/gocache'),
                   GOMODCACHE=str(ROOT/'.run/mod'),GOPATH=str(ROOT/'.run/gopath'))
    env.update(GOPROXY='off',GOTOOLCHAIN='local')
    BIN.mkdir(exist_ok=True)
    with tempfile.TemporaryDirectory(dir=BASE) as tmp:
        rep = {}
        def overlay(path, data):
            p=Path(tmp)/str(len(rep))
            p=p.with_suffix('.go')
            p.write_text(data)
            rep[str(source/path)]=str(p)
        # The comparison binary uses the same local DSN, worker ID allowance
        # and proxy topology; its scheduler, controllers and billing are unchanged.
        if source != (ROOT/'backend').resolve() and os.getenv('CAP_NEXT')!='1':
            for path in ('internal/infrastructure/postgres/pool.go','internal/repository/execution/turn.go',
                         'internal/bootstrap/runtime.go','internal/bootstrap/observe.go'):
                overlay(path,(ROOT/'backend'/path).read_text())
        bal='testkit/balancer/main.go'
        s=(source/bal).read_text()
        s=checked_replace(s,'for _, offset := range []int{10, 20} {','''n, err := strconv.Atoi(os.Getenv("CAP_"+name))
    if err!=nil || (n!=1 && n!=2 && n!=4) { log.Fatal("missing capacity lab replica count") }
    for replicaNumber:=1; replicaNumber<=n; replicaNumber++ {
        offset:=10*replicaNumber''')
        s=checked_replace(s,'for i := range 2 {','for i := range n {')
        s=checked_replace(s,'(index+uint64(i))%2','(index+uint64(i))%uint64(n)')
        s=checked_replace(s,'if !*onlyAPI {','if !*onlyAPI && os.Getenv("CAP_admin")!="0" {')
        s=checked_replace(s,'services[*port+3] = "transfer"','''}
    if !*onlyAPI && os.Getenv("CAP_transfer")!="0" {
        services[*port+3] = "transfer"''')
        s=checked_replace(s,'case "", "9010":','case "12610":\n            *port = 12610\n        case "", "9010":')
        overlay(bal,s)
        # Compact mode shares one process but not mock account state, catalogs,
        # listener addresses, credentials, durable receipts or wallet balances.
        path='testkit/starcreate/station.go'
        st=(source/path).read_text()
        st=checked_replace(st,'p config.Topology, video, image []byte','listen string, video, image []byte')
        st=checked_replace(st,'addr := p.Bind(p.Mock)','addr := "127.0.0.1:" + listen')
        st=checked_replace(st,'os.Getenv("RELAY_LISTEN_PORT")','listen')
        overlay(path,st)
        path='testkit/starcreate/main.go'
        s=(source/path).read_text()
        s=checked_replace(s,'"os/signal"','"os/signal"\n    "strings"')
        s=checked_replace(s,'''if err := serveStation(ctx, ports, video, picture); err != nil {
			log.Fatal(err)
		}''','''listeners := strings.Split(os.Getenv("CAP_MOCK_PORTS"), ",")
        done := make(chan error,len(listeners))
        for _, listen := range listeners {
            go func(){done <- serveStation(ctx,listen,video,picture)}()
        }
        for range listeners {
            if err := <-done; err!=nil { log.Fatal(err) }
        }''')
        if os.getenv('CAP_NEXT')=='1':
            s=checked_replace(s,'os.ReadFile("backend/testdata/mock.mp4")','os.ReadFile("next/work/720p.mp4")')
        overlay(path,s)
        manifest=Path(tmp)/'overlay.json'
        manifest.write_text(json.dumps(dict(Replace=rep)))
        subprocess.run(['go','build','-mod=readonly','-overlay',str(manifest),'-o',str(BIN)+'/',
                        './cmd/...','./testkit/starcreate','./testkit/balancer'],env=env,cwd=source,check=True)
    print("Capacity binaries ready")


def password():
    if os.getenv('CAP_PG_TCP') != '1':
        return None
    value = os.getenv('PGPASSWORD') or (BASE/'pgpass').read_text().strip()
    if not value:
        raise RuntimeError('missing capacity DB password')
    return value


def connect():
    pw=password()
    conn=psycopg2.connect(dbname=DBNAME,user='relay',host='127.0.0.1' if pw else str(BASE/'pgsocket'),
                          port=58439 if pw else 58431,password=pw or '',sslmode='disable',
                          application_name='capacity-fixture',connect_timeout=5,
                          options='-c search_path=relay,public,pg_catalog -c statement_timeout=120000')
    conn.autocommit=True
    with conn.cursor() as c:
        c.execute('select current_database(),current_user')
        if c.fetchone()!=(DBNAME,'relay'):
            raise RuntimeError('wrong database')
    return conn


def secret():
    return secrets.token_hex(32)


def make_lab(args):
    tenants=[dict(name=f'T{i:02d}',key=secret()) for i in range(1,args.tenants+1)]
    stations=[]
    ids=[i for i in [*range(1,100),0] if not (args.mixed and i==2)]
    if args.accounts>len(ids):
        raise ValueError('mixed mode accepts at most 99 StarCreate accounts')
    for j,i in enumerate(ids[:args.accounts]):
        code=f'STC-{i:02d}'
        # Identical controlled tariffs keep the scaled fleet comparable.
        stations.append(dict(code=code,key=secret(),port=12701+j,limit=args.max_inflight,
                             second=3.5,fixed=55,events=args.events,
                             extra=[dict(alias=f'K-{i:02d}-02',key=secret(),wallet='shared',events=args.events)]))
    if args.mixed:
        stations.append(dict(code='POK-02',key=secret(),port=12801,limit=args.max_inflight,second=0,fixed=60))
    return dict(tenants=tenants,stations=stations,adaptive=True,policy=args.policy,
                tenant_limit=args.tenant_limit,wall=args.wall or args.events)


def config():
    return json.loads(LAB.read_text())


def folder(station):
    return STATE / f"station-{station['port']}"


def seed(conn, lab):
    """Install only in an empty, isolated relay_cap lab. Preserve native admission."""
    public=multi_db._public(lab)
    stars=dict(public,stations=[s for s in public['stations'] if s['code']!='POK-02'])
    with conn, conn.cursor() as c:
        c.execute('set local search_path=relay,pg_catalog')
        c.execute("select set_config('relay.lab_config',%s,true)",(Json(stars),))
        c.execute((multi_db.FIXTURES/'seed.sql').read_text())
        if len(stars['stations'])!=len(public['stations']):
            c.execute("select set_config('relay.lab_config',%s,true)",(Json(public),))
            c.execute("select set_config('relay.pokoo_catalog',%s,true)",((ROOT/'backend/internal/pokoodata/catalog.json').read_text(),))
            c.execute((multi_db.FIXTURES/'pokoo.sql').read_text())
        for s in lab['stations']:
            c.execute("""select cr.scope_id from provider_credentials cr join accounts a on a.id=cr.account_id
                    join channels ch on ch.id=a.channel_id where ch.code=%s and a.alias=%s""",
                    (s['code'],'K-'+s['code'][4:]))
            sc,=c.fetchone()
            for cred in s.get('extra',()):
                c.execute("select add_starcreate_key(%s,%s,%s,%s,'shared',null)",
                          (sc,cred['alias'],'mock://isolated/'+s['code']+'/'+cred['alias'],s['limit']))
            c.execute('select set_scope_capacity(%s,%s)',(sc,s['limit']))
        c.execute((multi_db.FIXTURES/'turn.sql').read_text())
        c.execute('update tenants set max_outstanding=%s',(lab['tenant_limit'],))
        c.execute("update funding_pools set approved_mu=1000000000000")
        c.execute("""alter table dispatch_workers drop constraint dispatch_workers_worker_id_check,
                     add check(worker_id in ('worker1','worker2','worker3','worker4'))""")
        c.execute("analyze")


def initialize(manager):
    lab=manager.lab
    if not (STATE/'bin').exists():
        (STATE/'bin').symlink_to(BIN,target_is_directory=True)
    if (STATE/'bin').resolve()!=BIN:
        raise RuntimeError('unexpected binary path')
    for sub in ('backend','customer','admin'):
        target=BASE/sub
        if not target.exists():
            target.symlink_to(ROOT/sub,target_is_directory=True)
        if target.resolve()!=ROOT/sub:
            raise RuntimeError('unexpected static path')
    env=BASE/'.env'
    if not LAB.exists():
        if env.is_symlink():
            raise RuntimeError('refusing linked environment file')
        with env.open('w') as fp:
            os.chmod(env,0o600)
            fp.write(f"RELAY_API_KEY={lab['tenants'][0]['key']}\nRELAY_ADMIN_KEY={secret()}\nRELAY_MASTER_KEY={secret()}\n")
        with LAB.open('x') as fp:
            json.dump(lab,fp)
    if env.is_symlink() or {line.partition('=')[0] for line in env.read_text().splitlines()}!={'RELAY_API_KEY','RELAY_ADMIN_KEY','RELAY_MASTER_KEY'}:
        raise RuntimeError('capacity lab accepts only synthetic keys and local file storage')
    subprocess.run([BIN/'transfer','-migrate'],cwd=BASE,env=manager.environment('migrate'),check=True)
    db=connect()
    try:
        with db.cursor() as c:
            c.execute("select count(*) from tenants")
            if c.fetchone()[0]==1:
                seed(db,lab)
            c.execute("select t.name,encode(k.key_digest,'hex') from tenants t join api_keys k on k.tenant_id=t.id")
            if dict(c.fetchall())!={t['name']:hashlib.sha256(t['key'].encode()).hexdigest() for t in lab['tenants']}:
                raise RuntimeError('tenant mismatch, use fresh database and .run/cp/.run')
            c.execute("""select ch.code,jsonb_agg(pc.entry order by pc.upstream_model)::text from provider_catalog pc
              join provider_credentials cr on cr.scope_id=pc.scope_id join accounts a on a.id=cr.account_id
              join channels ch on ch.id=a.channel_id where a.alias='K-'||right(ch.code,2) group by ch.code""")
            catalogs=dict(c.fetchall())
            if set(catalogs)!={s['code'] for s in lab['stations']}:
                raise RuntimeError('unexpected station set')
            for s in lab['stations']:
                directory=folder(s)
                directory.mkdir(exist_ok=True)
                for fn,data in [('station.json',json.dumps(s)),('catalog.json',catalogs[s['code']])]:
                    path=directory/fn
                    if not path.exists():
                        path.write_text(data)
                    elif json.loads(path.read_text())!=json.loads(data):
                        raise RuntimeError('unexpected station fixture')
    finally:
        db.close()


class Capacity(services.Manager):
    def __init__(self,args,lab):
        self.lab=lab
        self.replicas={'api':args.api,'admin':args.admin,'transfer':args.transfer,'worker':args.workers}
        self.mock_ports=[s['port'] for s in lab['stations']]
        self.compact=args.compact
        ports={'mock'+str(i):p for i,p in enumerate(self.mock_ports[:1] if self.compact else self.mock_ports,1)}
        ports['balancer']=BASE_PORT+5
        for name,offset in [('admin',2),('transfer',3),('api',0),('worker',4)]:
            for i in range(1,self.replicas[name]+1):
                ports[name+str(i)]=BASE_PORT+10*i+offset
        super().__init__(BASE,ports,URL+'/')

    def role(self,name):
        return name.rstrip('0123456789')

    def environment(self,name):
        role=self.role(name)
        env={k:v for k,v in os.environ.items() if k in ('PATH','HOME','LANG','TZ','TMPDIR','GOMAXPROCS','GOMEMLIMIT')}
        env.update(RELAY_MULTI_LAB='1',RELAY_API_PORT=str(BASE_PORT),RELAY_ADMIN_PORT=str(BASE_PORT+2),
                   RELAY_MOCK_PORT=str(self.mock_ports[0]),RELAY_TRANSFER_PORT=str(BASE_PORT+3),
                   RELAY_LISTEN_PORT=str(self.ports.get(name,BASE_PORT+13)))
        if role=='mock':
            env['CAP_MOCK_PORTS']=','.join(map(str,self.mock_ports)) if self.compact else str(self.ports[name])
            if self.lab['wall']:
                env['RELAY_MOCK_DURATION']='wall'
            if self.lab['stations'][0].get('events'):
                env['RELAY_MOCK_EVENTS']='1'
        elif role=='balancer':
            env.update({'CAP_'+k:str(v) for k,v in self.replicas.items()})
        else:
            env.update(RELAY_POLICY_DB='cap',PGAPPNAME='cap-'+name,
                       RELAY_CAP_OBSERVE=os.getenv('RELAY_CAP_OBSERVE','1'))
            pw=password()
            if pw:
                env.update(CAP_PG_TCP='1',PGPASSWORD=pw)
            if os.getenv('CAP_NEXT')=='1' and role in ('transfer','migrate'):
                import re
                w=BASE/'next/work'
                s3=json.loads((w/'s3.json').read_text())
                bucket=json.loads((w/'local-bucket.json').read_text())['Bucket']
                prefix=os.environ['CAP_NEXT_PREFIX']
                if not (s3['STORAGE_LOCAL_ENDPOINT']=='https://127.0.0.1:58443' and
                        re.fullmatch('relay-load-[a-f0-9]{24}',bucket) and
                        re.fullmatch('relay-next-[a-z0-9-]{2,30}',prefix)):
                    raise RuntimeError('isolated storage required')
                env.update(SNAP_STORAGE_FILE=str(w/'s3.json'), S3_REGION='us-east-1', S3_BUCKET=bucket,
                    S3_PREFIX=prefix, SSL_CERT_FILE=str(w/'s3-config/server.crt'))
            if role=='worker':
                env.update(RELAY_WORKER_ID=name,CAP_WORKERS=str(self.replicas['worker']),
                           RABBITMQ_URL=f'amqp://relay:relay-local-only@127.0.0.1:{MQ_PORT}/')
        return env

    def process_log(self,name):
        if (self.role(name)=='worker' and os.getenv('CAP_NEXT')=='1'
                and os.getenv('CAP_LONG_LOG')=='1'):
            from through_log import compressed_log
            return compressed_log(self.run_dir/(name+'.log'))
        return super().process_log(name)

    def start(self,name):
        super().start(name)
        if self.compact and name=='mock1':
            deadline=time.monotonic()+30
            for port in self.mock_ports:
                while not services.healthy('mock',port):
                    if not self.alive(name) or time.monotonic()>=deadline:
                        raise RuntimeError(f'capacity mock {port} not ready')
                    time.sleep(.04)

    def handle(self,parts):
        if len(parts)==2 and parts[0]=='crash' and parts[1] in self.ports:
            name=parts[1]
            if self.alive(name):
                self.children[name].kill()
                self.children[name].wait(timeout=10)
            return self.status()
        return super().handle(parts)


def command(*args):
    return services.command(*args,endpoint=SOCKET)


def main():
    os.umask(0o077)
    ap=argparse.ArgumentParser(description=__doc__)
    parsers=ap.add_subparsers(dest='action',required=True)
    b=parsers.add_parser('build')
    b.add_argument('--backend',type=Path,default=ROOT/'backend')
    run=parsers.add_parser('run')
    run.add_argument('--tenants',type=int,default=100)
    run.add_argument('--accounts',type=int,default=1)
    run.add_argument('--max-inflight',type=int,default=96)
    run.add_argument('--tenant-limit',type=int,default=128)
    run.add_argument('--policy',choices=['cost','speed','balanced'],default='cost')
    run.add_argument('--mixed',action='store_true')
    run.add_argument('--wall',action='store_true')
    run.add_argument('--events',action='store_true')
    run.add_argument('--compact',action='store_true')
    for name,count in [('api',2),('transfer',2),('workers',2),('admin',1)]:
        run.add_argument('--'+name,type=int,choices=[1,2,4] if name=='api' else [0,1,2,4],default=count)
    for action in ('status','shutdown','crash','start','stop','restart'):
        parser=parsers.add_parser(action)
        if action not in ('status','shutdown'):
            parser.add_argument('name')
    args=ap.parse_args()
    if args.action not in ('build','run'):
        print(json.dumps(command(args.action,*([args.name] if hasattr(args,'name') else []))))
        return
    if BASE.is_symlink() or STATE.is_symlink() or BIN.is_symlink():
        raise RuntimeError('capacity root and private runtime must not be symbolic links')
    BASE.mkdir(parents=True,exist_ok=True)
    with (BASE/'lab.lock').open('a') as lock:
        fcntl.flock(lock,fcntl.LOCK_EX | fcntl.LOCK_NB)
        if args.action=='build':
            build(args.backend)
            return
        if (BASE/'PAUSE').exists():
            raise SystemExit('Capacity suite paused between isolated runs for review')
        if not (2<=args.tenants<=1000 and 1<=args.accounts<=100 and 1<=args.max_inflight<=10000 and 1<=args.tenant_limit<=10000):
            ap.error('tenants must be 2..1000, accounts 1..100, outstanding and inflight limits 1..10000')
        STATE.mkdir(exist_ok=True)
        desired=make_lab(args)
        lab=config() if LAB.exists() else desired
        if (multi_db._public(lab)['stations']!=multi_db._public(desired)['stations']
            or len(lab['tenants'])!=args.tenants or lab['wall']!=desired['wall']
            or lab['stations'][0].get('events')!=args.events or lab['policy']!=args.policy
            or lab['tenant_limit']!=args.tenant_limit):
            raise RuntimeError('fixture changed. Archive .run/cp/.run and provide a new empty relay_cap database.')
        manager=Capacity(args,lab)
        for port in sorted({*manager.ports.values(),*manager.mock_ports,BASE_PORT,BASE_PORT+2,BASE_PORT+3}):
            with socket.socket() as probe:
                probe.setsockopt(socket.SOL_SOCKET,socket.SO_REUSEADDR,1)
                probe.bind(('127.0.0.1',port))
        initialize(manager)
        manager.run()


if __name__=='__main__':
    main()
