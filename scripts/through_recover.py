"""Evidence-only recovery after the last sender stops. Loopback CAP_NEXT database only.
No POST, no synthetic outcome, no balance adjustment. Dry check the entire batch first.
"""
import cap_receipt as receipt
from through_run import *
from psycopg2.extras import RealDictCursor

def recover(tag,apply=False):
    require_stack()
    folder=RESULT/tag
    assert re.fullmatch('[a-z][a-z0-9-]{1,26}',tag)
    run=read(folder/'run.json')
    last=run['steps'][-1][0]
    final=read(folder/last/'http/summary.json')
    assert not final['interrupted'] and final['prefix']==tag+'-'+last
    assert (STATE/'manager.sock').exists() and not (folder/'audit.json').exists()
    lab=read(STATE/'lab.json')
    assert lab['wall'] and len(lab['stations'])==run['accounts']
    sample=digest(WORK/'720p.mp4')
    assert sample==run['media']['sha256']
    result=dict(applied=apply,checked=[],attached=0)
    with contextlib.closing(db()) as c:
        c.autocommit=False
        c.set_session(readonly=not apply)
        with c,c.cursor(cursor_factory=RealDictCursor) as cur:
            cur.execute("""select t.idem_key,a.id::text, a.sent_at<now()-interval '35 seconds' expired,
                    a.state='unknown' and a.upstream_id is null eligible,
                    exists(select 1 from dispatch_evidence e where e.attempt_id=a.id) has_event
                from tasks t left join attempts a on a.task_id=t.id and a.finished_at is null
                where t.terminal_at is null and a.state='unknown' and a.upstream_id is null order by t.id""")
            todo=cur.fetchall()
            assert todo and all(x['expired'] and x['eligible'] for x in todo)
            for item in todo:
                key=item['idem_key']
                prefix,idx=key.rsplit('-',1)
                assert idx.isdecimal() and prefix in {tag+'-'+s[0] for s in run['steps']}
                q=receipt.IDENTITY.replace("strpos(t.params->>'prompt','[timeout]')>0","strpos(t.params->>'prompt','[timeout]')=0")
                if not item['has_event']:
                    q=q.replace("join dispatch_evidence e on e.attempt_id=a.id and e.event_key='submit'", "")
                    q=q.replace("e.outcome='unknown' and e.upstream_id is null and not e.retryable",
                           "a.sent_at<now()-interval '35 seconds' and not exists(select from dispatch_evidence e where e.attempt_id=a.id)")
                cur.execute(q+(' for update of t' if apply else ''),(item['id'],key))
                matches=cur.fetchall()
                assert len(matches)==1,'unknown lacks identity proof'
                row=matches[0]
                remote,evidence=receipt.verify(row,lab,sample,True)
                result['checked'].append(dict(client=key,station=row['code'],receipt_digest=evidence.split(':')[-1],
                                               upstream_id=hashlib.sha256(remote.encode()).hexdigest()[:24]))
                if apply:
                    receipt.attach(cur,row,remote,evidence)
                    result['attached']+=1
    return result

def reconcile(tag):
    folder=RESULT/tag
    dry=recover(tag)
    put(folder/'receipt-dry.json',dry)
    live=recover(tag,True)
    assert live['checked']==dry['checked'] and live['attached']==len(dry['checked'])
    put(folder/'receipt-apply.json',live)
    return live['attached']

if __name__=='__main__':
    if len(sys.argv)==3 and sys.argv[2]=='--apply':print(reconcile(sys.argv[1]))
    else:print(recover(sys.argv[1]))
