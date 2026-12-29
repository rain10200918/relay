"""Reproduce the before/after workload in a new, isolated local 8910 lab.

This sequence intentionally stops processes. It never changes the poll limits,
resets Redis or grants funds. Each stage keeps its own log and JSON snapshots.
"""
import argparse
import datetime
import re
import subprocess
import sys
import time
from pathlib import Path

import bench_run as b

def log(*items):
    print(datetime.datetime.now().isoformat(timespec='seconds'), *items, flush=True)

def cold_window():
    log('wait for previous Redis minute to expire naturally')
    b.wait_for(lambda: b.poll_count()==0, timeout=85, interval=.5)

def run(name):
    path=b.BASE/(name+'.log')
    cli=['bench_run.py',name] if name!='diagnose' else ['bench_diagnose.py']
    log('running',name)
    with path.open('w') as out:
        result=subprocess.run([sys.executable,'-u',Path(__file__).with_name(cli[0]),*cli[1:]],
                              stdout=out,stderr=subprocess.STDOUT)
    if result.returncode:
        raise RuntimeError(f'{name} failed. See {path}')
    b.ensure()
    b.idle()
    log('completed',name)

def collect():
    b.LABEL=datetime.datetime.now().strftime('b%y%m%d%H%M%S')
    result=b.audit('final')
    report=result['global']
    w=result['window']
    locks=b.value('select deadlocks from pg_stat_database where datname=current_database()')
    events=[]
    pg=(b.STATE/'pg.log').read_text()
    for block in re.split(r'(?m)(?=^20[0-9-]+ [0-9:.]+ \S+ \[\d+\] ERROR:  deadlock detected)',pg)[1:]:
        events.append(dict(t=block[:23],statements=re.findall(r'Process \d+: select (\w+)\(',block.split('HINT:',1)[0])))
    b.save('locks',events)
    log('deadlocks',locks,'classified',len(events))
    assert w['orders']==w['accepted_published']==4885
    assert w['status']=={'succeeded':178,'canceled':4700,'failed':7}
    assert w['authorized_mu']==3329700000 and w['captured_mu']==762200000 and w['released_mu']==2567500000
    assert report['customer']['available_mu']==237800000
    assert report['procurement']['spent_mu']==52573000
    for section in ('customer','dispatch','procurement'):
        for k,v in report[section].items():
            if k not in ('available_mu','spent_mu','open_cases','slots'):
                assert not v,(section,k,v)
    assert report['dispatch']['open_cases']=={'poll_refunded':2}
    for x in report['dispatch']['slots'].values():
        assert x['occupied']==0 and x['peak']<=x['max_active']==8,x
    assert locks==len(events)==0
    log('PASS global billing, receipts, capacity, queue and deadlocks')

def main():
    parser=argparse.ArgumentParser()
    parser.add_argument('--await-normal',action='store_true',help='attach to a running first round in a clean lab')
    args=parser.parse_args()
    b.db=b.connect()
    b.ensure()
    if args.await_normal:
        b.wait_for(lambda:any(b.RESULTS.glob('*-normal-audit.json')),timeout=320,interval=1)
        b.idle()
        assert b.value('select count(*) from tasks')==64
    else:
        if b.value('select count(*) from tasks') or list(b.RESULTS.glob('*.json')):
            raise RuntimeError('Requires a fresh benchmark directory. Keep existing data and use a separate project copy.')
        run('normal')
    cold_window()
    run('chaos')
    run('admission')
    # The previous run had a two-minute queue of canceled entries. Allow old
    # polls to leave the measured window without adding artificial work.
    cold_window()
    run('probe')
    run('diagnose')
    assert b.poll_count()==8
    run('mixed')
    run('media')
    run('reads')
    collect()

if __name__=='__main__':
    main()
