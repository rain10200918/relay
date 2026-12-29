"""Run real-clock mixed-provider tests one lab at a time, with isolated snapshots."""
import argparse
from datetime import datetime, timezone
import fcntl
import hashlib
import json
import os
from pathlib import Path
import shutil
import subprocess
import sys
import time
import zipfile

ROOT = Path(__file__).resolve().parents[1]
BUNDLE = '4eeedf7d9b42a21c91e931f2924c6de7697ff282c84a80cd2fc9ee789fa05bc6'
PROFILES = ('cost','speed','balanced')


def fix_legacy_check(where):
    # Only correct the historical post-run assertion. Keep the workload,
    # simulator and benchmarked worker binaries from the signed-off snapshot.
    script=where/'scripts/unified_verify.py'
    contents=script.read_text()
    old="    assert stats['submits'] == counts[POK] and stats['downloads'] == sum(x[6] == POK for x in readback)"
    assert contents.count(old)==1
    script.write_text(contents.replace(old, '''    assert stats['submits'] == counts[POK]
    assert stats['downloads'] == sum(x[19] for x in readback if x[6] == POK)
    candidates['pok_downloads'] = stats['downloads']
    candidates['transfer_retries'] = sum(x[19]-1 for x in readback)'''))


def prepare(where, archive, snap, local_pg, first_pass=False):
    where.mkdir(parents=True, exist_ok=False)
    if archive:
        if hashlib.sha256(archive.read_bytes()).hexdigest() != BUNDLE:
            raise ValueError('expected the previous cost-default release')
        with zipfile.ZipFile(archive) as z:
            for name in z.namelist():
                parts = Path(name).parts
                if len(parts)<3 or parts[:2] not in (('relay','backend'), ('relay','scripts')):
                    continue
                dst = where.joinpath(*parts[1:])
                dst.parent.mkdir(exist_ok=True,parents=True)
                dst.write_bytes(z.read(name))
        fix_legacy_check(where)
    else:
        for part in ('backend','scripts'):
            shutil.copytree(ROOT/part,where/part,ignore=shutil.ignore_patterns('__pycache__'))
    if first_pass:
        patch=(ROOT/'scripts/serial_pilot.patch').read_bytes()
        subprocess.run(['git','apply','--no-index','-p1','-'],cwd=where,input=patch,check=True)
    for app in ('customer','admin'):
        (where/app).symlink_to(ROOT/app,target_is_directory=True)
    if snap:
        (where/'.env').symlink_to(ROOT/'.env')
    (where/'.run').mkdir()
    pg_path='.run/b/.run' if local_pg else '.run/mpg'
    if len(os.fsencode(where/pg_path/'pgsocket/.s.PGSQL.58431'))>=104:
        raise RuntimeError('choose a shorter private lab root for Unix sockets')
    if local_pg:
        # Keep an independent database per policy. Some macOS development
        # machines cannot allocate another PostgreSQL shared memory ID.
        (where/'.run/b').symlink_to(ROOT/'.run/b',target_is_directory=True)
        name='relay_serial_'+where.name+'_'
        for rel, token in [('scripts/multi_up.sh','name="relay_'), ('scripts/multi_cluster.py',"DBNAME = 'relay_"),
                           ('backend/internal/infrastructure/postgres/pool.go','cfg.ConnConfig.Database = "relay_')]:
            p=where/rel
            s=p.read_text()
            if s.count(token)!=1:
                raise ValueError(rel)
            p.write_text(s.replace(token,token.replace('relay_',name)))
    digest=hashlib.sha256()
    for p in sorted((where/'backend').rglob('*')):
        if p.is_file():
            digest.update(str(p.relative_to(where)).encode()+b'\0'+hashlib.sha256(p.read_bytes()).digest())
    (where/'snapshot').write_text(digest.hexdigest()+'\n')


def now():
    return datetime.now(timezone.utc).isoformat()


def execute(where, profile, snap):
    lab='mz'+str(PROFILES.index(profile)+1)
    env={k:v for k,v in os.environ.items() if k in ('PATH','HOME','TMPDIR','LANG','TZ','DOCKER_HOST','DOCKER_CONTEXT')}
    if (ROOT/'.run/go/bin/go').exists():
        env.update(PATH=f"{ROOT}/.run/go/bin:"+env['PATH'],GOCACHE=str(ROOT/'.run/gocache'),
                   GOMODCACHE=str(ROOT/'.run/mod'),GOPATH=str(ROOT/'.run/gopath'))
    env.update(MULTI_POLICY='last_'+profile, MULTI_USE_SNAP=str(int(snap)),MULTI_MAX_INFLIGHT='96',
               GOPROXY='off',GOTOOLCHAIN='local')
    if (where/'.run/b').is_symlink():
        env['RELAY_USE_BENCH_PG']='1'
    if list(where.parent.glob('*/.run/mz*/.run/manager.sock')) or list((ROOT/'.run').glob('mz*/.run/manager.sock')):
        raise RuntimeError('another long test is active')
    if (where/'.run'/lab).exists():
        raise RuntimeError('dedicated empty lab required')
    stamp=dict(strategy=profile,boot=now(),snapshot=(where/'snapshot').read_text().strip())
    path=where/(profile+'.json')
    def record():
        path.write_text(json.dumps(stamp,indent=2)+'\n')
        print(now(),where.name,profile,tuple(stamp)[-1],flush=True)
    record()
    boot=where/(profile+'.log')
    with boot.open('xb') as out:
        manager=subprocess.Popen(['bash','scripts/multi_up.sh'],cwd=where,env=env,stdout=out,stderr=subprocess.STDOUT)
    for _ in range(360):
        if manager.poll() is not None:
            raise RuntimeError(f'{profile} startup failed, inspect {boot}')
        if 'Relay ready http://127.0.0.1:' in boot.read_text():
            break
        time.sleep(1)
    else:
        raise TimeoutError('startup')
    time.sleep(4)
    stamp['traffic']=now()
    record()
    with (where/(profile+'-run.log')).open('xb') as out:
        driver=subprocess.run([sys.executable,'-u','scripts/unified_run.py'],cwd=where,env=env,stdout=out,stderr=subprocess.STDOUT)
    if driver.returncode or not (where/'.run'/lab/'metrics/verified.json').is_file():
        raise RuntimeError(f'{profile} failed. Preserved the running lab for inspection')
    stamp['verified']=now()
    record()
    with (where/(profile+'-stop.log')).open('xb') as out:
        subprocess.run(['bash','scripts/multi_down.sh'],check=True,cwd=where,env=env,stdout=out,stderr=subprocess.STDOUT)
    if manager.wait(timeout=60)!=0:
        raise RuntimeError('supervisor did not stop cleanly')
    stamp['stopped']=now()
    record()


def main():
    if not __debug__:
        raise RuntimeError('assertions required')
    ap=argparse.ArgumentParser(description=__doc__)
    ap.add_argument('--root',type=Path,required=True)
    ap.add_argument('--archive',type=Path)
    mode=ap.add_mutually_exclusive_group()
    mode.add_argument('--first-pass',action='store_true',help='apply the short-lived pre-refinement price guard to a private copy')
    mode.add_argument('--refine-cost',action='store_true',help='repeat only cost with final guard and separate storage')
    ap.add_argument('--snap',action='store_true')
    ap.add_argument('--bench-pg',action='store_true',help='use separate databases on a running local Relay bench server')
    args=ap.parse_args()
    os.umask(0o077)
    folder=args.root.resolve()
    folder.mkdir(mode=0o700,exist_ok=True,parents=True)
    with (folder/'serial.lock').open('a') as guard:
        fcntl.flock(guard,fcntl.LOCK_EX|fcntl.LOCK_NB)
        if args.archive and (args.first_pass or args.refine_cost):
            ap.error('archive requires a baseline run')
        where=folder/('old' if args.archive else 'opt' if args.refine_cost else 'new')
        prepare(where,args.archive,args.snap,args.bench_pg,first_pass=args.first_pass)
        for profile in (('cost',) if args.refine_cost else PROFILES):
            execute(where,profile,args.snap)
        print('PASS',where.name,flush=True)


if __name__=='__main__':
    main()
