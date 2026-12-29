"""Reproduce independent, single-machine, serial phases. Use a fresh lab for a complete rerun."""
import argparse
import os
from cap_cases import *
from cap_soak import endurance

def capacity(tag='inflight'):
    # The 1000-tenant request stream is independent of actual acceptance.
    # Track all three counts: active orders, waiting queue and provider in-flight.
    try:
        boot(tag,'--accounts 50 --tenants 1000 --workers 1 --admin 1 --api 2 --transfer 2 --wall')
        go(tag+'/live','-create 8 -duration 150s -orders 1150 -wall 300 -query 25 -active -limit 1200',2,True,3,1200)
        check(tag)
    finally:stop()
    archive(tag)

def saturation(tag='saturation'):
    try:
        boot(tag,'--accounts 100 --tenants 1000 --workers 1 --admin 1 --api 2 --transfer 2 --wall')
        # Keep the full permit journal for the offline rolling-window audit.
        # This Redis instance belongs to this lab only and is retired at archive().
        assert rclient().config_set('auto-aof-rewrite-percentage',0)
        go(tag+'/live','-create 12 -duration 250s -orders 3000 -wall 300 -query 25 -active -limit 3000',2,True,5,1750)
        check(tag)
    finally:stop()
    archive(tag)

def steady(tag='steady',rates=(2,3,4,5),duration=420):
    # Increasing rate without clearing the prior cohort. Each stage exceeds
    # one provider lifetime. Only the very last stage drains the whole lab.
    try:
        boot(tag,'--accounts 50 --tenants 1000 --workers 1 --admin 1 --api 2 --transfer 2 --wall')
        assert rclient().config_set('auto-aof-rewrite-percentage',0)
        for rate in rates:
            go(f'{tag}/rate{rate}',f'-create {rate} -duration {duration}s -wall 300 -query 25 -active -limit 6000',2,rate==rates[-1],3,1500)
        check(tag)
    finally:stop()
    archive(tag)

def reverse(tag='reverse'):
    # Force the first submit to Pokoo without changing routing/billing rows.
    # Restore simulated StarCreate health after the explicit refusals.
    assert not (STATE/'lab.json').exists()
    marker=STATE/'station-12701/unhealthy'
    def restore(start,driver,folder):
        time.sleep(6)
        marker.rename(marker.with_name('probe-completed'))
        put(folder/'recovery.json',dict(starcreate_visible_after_s=time.monotonic()-start))
    try:
        boot(tag,'--accounts 1 --mixed --tenants 100 --workers 1 --admin 0 --api 2 --transfer 1 --wall')
        marker.touch(exist_ok=False)
        time.sleep(1.5)
        go(tag+'/live','-create 3 -duration 4s -orders 12 -wall 30 -faults pok-reject',2,True,1,160,restore)
        stats=check(tag)
        # The 30s refusal breaker protects the remainder of this burst.
        assert stats['delivered']==12 and stats['rejected']==2
    finally:stop()
    archive(tag)

def reverse_repeat(tag='reverse-repeat',admin=1):
    # Re-arm the same two failures only after the previous burst has drained
    # and the refusal window has elapsed, without modifying any policy or SQL.
    assert not (STATE/'lab.json').exists()
    marker=STATE/'station-12701/unhealthy'
    def restore(start,driver,folder):
        time.sleep(6)
        marker.rename(marker.with_name('restored-'+folder.name))
        put(folder/'recovery.json',dict(starcreate_visible_after_s=time.monotonic()-start))
    try:
        boot(tag,f'--accounts 1 --mixed --tenants 100 --workers 1 --admin {admin} --api 2 --transfer 1 --wall')
        for i in range(6):
            marker.touch(exist_ok=False)
            time.sleep(1.5)
            start=time.monotonic()
            go(f'{tag}/batch{i}','-create 1 -duration 2s -orders 2 -wall 30 -faults pok-reject',2,True,2,180,restore)
            if i!=5:time.sleep(max(0,35-(time.monotonic()-start)))
        if not admin:
            with contextlib.closing(db()) as c:
                put(RESULT/tag/'health.json',one(c,"""select extract(epoch from clock_timestamp())::float8 as ts,
                    count(*) as n,max(extract(epoch from observed_at))::float8 newest_seen,
                    count(*) filter(where observed_at>=now()-interval '2 minutes') as fresh,
                    count(*) filter(where breaker='closed') as closed from route_health"""))
        stats=check(tag)
        assert stats['delivered']==stats['rejected']==(12 if admin else 6)
    finally:stop()
    archive(tag)

def save_retry(tag='save-retry'):
    # Only the private empty cp database. A sequence (non-transactional) proves
    # exactly two local writes for the first task, even after forced rollback.
    assert not (STATE/'lab.json').exists() and tag=='save-retry'
    owned('pg')
    try:
        boot(tag,'--accounts 1 --tenants 100 --api 2 --workers 1 --transfer 1 --admin 0 --wall')
        with contextlib.closing(db()) as c:
            assert one(c,"select current_database() n")['n']=='relay_cap' and metrics(c)['orders']==0
            query(c,"""create sequence relay.fixture_submit_saves;
                create function relay.fixture_slow_receipt() returns trigger language plpgsql as $$
                begin
                  if new.event_key='submit' and new.outcome in ('accepted','running')
                    and exists(select from relay.attempts a join relay.tasks t on t.id=a.task_id
                        where a.id=new.attempt_id and t.idem_key='save-retry-live-0') then
                      if nextval('relay.fixture_submit_saves')=1 then
                        perform pg_sleep(5.5);
                        raise exception 'simulated first receipt write rollback' using errcode='40001';
                      end if;
                  end if;
                  return new;
                end $$;
                create trigger fixture_delay before insert on relay.dispatch_evidence
                for each row execute function relay.fixture_slow_receipt()""")
        go(tag+'/live','-create 2 -duration 6s -orders 12 -wall 30',2,True,1,120)
        with contextlib.closing(db()) as c:
            proof=one(c,"""select (select last_value from fixture_submit_saves) as db_save_calls,
                (select count(*) from dispatch_evidence where attempt_id=a.id and event_key='submit') as evidence,
                (select count(*) from app_channel_events where attempt_id=a.id and stage='submit') as submit_events,
                (select count(*) from attempts where task_id=t.id) as attempts,
                (select count(*) from exception_cases where task_id=t.id) as exceptions,
                t.status from tasks t join attempts a on a.task_id=t.id where t.idem_key='save-retry-live-0'""")
            put(RESULT/tag/'injection.json',proof)
            assert proof==dict(db_save_calls=2,evidence=1,submit_events=1,attempts=1,exceptions=0,status='succeeded'),proof
        stats=check(tag)
        assert stats['delivered']==12 and not stats['exception_cases']
    finally:stop()
    archive(tag)

def exercise(command_name):
    if command_name=='base':
        subprocess.run([sys.executable,'scripts/cap_env.py','build','--backend',str(BASE/'orig/relay/backend')],check=True)
        stages_api('base-api1',1)
        series([('base-s01',1,1,1,24)]+[(f'base-s{n}',n,1,1,120) for n in [10,25,50]])
    elif command_name=='build':
        subprocess.run([sys.executable,'scripts/cap_env.py','build'],check=True)
    elif command_name=='test':
        subprocess.run(['bash','scripts/cap_test.sh'],check=True)
    elif command_name=='api':
        for n in [1,2,4]:stages_api('new-api'+str(n),n)
        stages_api('control-api1',1,True)
    elif command_name=='mixed':
        tag='mixed-api2'
        try:
            boot(tag,'--accounts 1 --tenants 1000 --api 2 --workers 0 --transfer 0 --admin 1')
            go(tag+'/prime','-create 100 -duration 10s -limit 10000',2)
            go(tag+'/combined','-create 100 -query 500 -active -duration 80s -limit 10000',2)
            with contextlib.closing(db()) as c:
                put(RESULT/tag/'backlog.json',metrics(c))
                cancel_waiting(c)
        finally:stop()
        archive(tag)
    elif command_name=='scale':
        series([('small-s01',1,1,1,24)]+[(f'new-s{n:02}',n,1,1,120) for n in [1,5,10,25,50,100]])
    elif command_name=='replicas':
        series([(f'new-w{n}',10,n,1,120) for n in [2,4]]+[(f'new-t{n}',10,1,n,120) for n in [2,4]])
    elif command_name=='faults':
        endurance('faults',False)
    elif command_name=='reverse':
        reverse()
    elif command_name=='reverse-stale':
        reverse_repeat('reverse-stale',0)
    elif command_name=='reverse-repeat':
        reverse_repeat()
    elif command_name=='steady':
        steady()
    elif command_name=='faults-retry':
        endurance('faults-retry',False)
    elif command_name=='save-retry':
        save_retry()
    elif command_name=='safe':
        steady('safe',(2,),840)
    elif command_name=='confirm':
        steady('confirm',(3,),840)
    elif command_name=='lower':
        steady('lower',(1,2,3))
    elif command_name=='saturation':
        saturation()
    elif command_name=='soak-final':
        endurance('soak-final',True)
    elif command_name=='faults-final':
        endurance('faults-final',False)
    elif command_name=='inflight':
        capacity()
    elif command_name=='soak':
        endurance()
    else:raise ValueError(command_name)

if __name__=='__main__':
    ap=argparse.ArgumentParser(description=__doc__)
    ap.add_argument('stages',nargs='+',choices=['base','test','build','api','faults','mixed','scale','replicas','inflight','soak','faults-final','soak-final','saturation','steady','reverse','reverse-repeat','lower','save-retry','faults-retry','reverse-stale','confirm','safe'])
    ap.add_argument('--await-lock',action='store_true')
    a=ap.parse_args()
    os.umask(0o077)
    with serial(a.await_lock):
        for name in a.stages:
            note('starting',name)
            exercise(name)
            note('complete',name)
