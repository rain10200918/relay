"""Inspect one archived experiment without replaying provider requests. ANALYZE uses a private DB clone."""
from cap_watch import *
from cap_cases import owned,serial
import argparse
def extract(root):
    base=root/'internal/repository/execution'
    sql=(base/'dispatch.go').read_text().split('const pricedRoutes = `')[1].split('`')[0]
    return sql+(base/'smart.go').read_text().split('const adaptiveRoute = pricedRoutes + `')[1].split('`')[0]
def plan(name,tag,sql,run=False):
    assert re.fullmatch('[a-z0-9-]+',name) and re.fullmatch('[a-z0-9-]+',tag)
    opts=dict(host='127.0.0.1',port=58439,user='relay',password=(BASE/'pgpass').read_text().strip(),connect_timeout=4,
        options='-c search_path=relay,pg_catalog -c statement_timeout=20000')
    target='cp_save_'+name.replace('-','_')
    owned('pg')
    if run:
        clone='cp_plan_'+name.replace('-','_')
        c=psycopg2.connect(dbname='postgres',**opts)
        c.autocommit=True
        if not query(c,'select 1 from pg_database where datname=%s',(clone,)):
            query(c,'create database '+clone+' template '+target)
        target=clone
        c.close()
    c=psycopg2.connect(dbname=target,**opts)
    try:
        if run:
            query(c,"update route_health set observed_at=now(),price_checked_at=now()")
            query(c,"update provider_model_gate set checked_at=now(), valid_until=now()+interval '30 minutes'")
        else:c.set_session(readonly=True)
        args=one(c,"select id::text id,array(select id::text from provider_scopes) scopes from tasks where status='succeeded' order by created_at limit 1")
        with c.cursor() as cur:
            cur.execute('SET LOCAL plan_cache_mode=force_generic_plan')
            cur.execute('prepare replay_route(uuid,text[]) as '+sql)
            cur.execute('explain (format json'+(',analyze,buffers,timing on' if run else '')+') execute replay_route(%s,%s)',(args['id'],args['scopes']))
            doc=cur.fetchone()[0][0]
            put(RESULT/'plans'/(name+'-'+tag+'.json'),doc)
            rows=[]
            def scan(n,indent=''):
                loops=n.get('Actual Loops',0)
                desc=indent+n['Node Type']+' '+n.get('Relation Name',n.get('CTE Name',n.get('Subplan Name','')))
                cost=loops*n.get('Actual Total Time',0)
                rows.append((cost,desc[:76],n['Plan Rows'],loops,n.get('Actual Rows',0),n.get('Rows Removed by Join Filter',0),n.get('Join Filter','')[:86]))
                for p in n.get('Plans',[]):scan(p,indent+' ')
            scan(doc['Plan'])
            print('ms',doc.get('Execution Time'),len(rows),'nodes')
            for row in (sorted(rows,reverse=True)[:18] if run else [r for r in rows if 'Loop' in r[1] or 'CTE Scan' in r[1]][-28:]): print(*row)
    finally:c.rollback();c.close()
if __name__=='__main__':
    ap=argparse.ArgumentParser()
    ap.add_argument('name')
    ap.add_argument('tag')
    ap.add_argument('--backend',type=Path,default=Path('backend'))
    ap.add_argument('--analyze',action='store_true')
    a=ap.parse_args()
    if a.analyze:
        with serial():plan(a.name,a.tag,extract(a.backend),True)
    else:plan(a.name,a.tag,extract(a.backend))

