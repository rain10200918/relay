"""Read-only diagnostics, using the same order lookup as the API."""
import re
import statistics
import bench_run as b


def scan(plan):
    if plan.get("Relation Name")=="tasks":
        return {k:plan[k] for k in ("Node Type","Rows Removed by Filter","Index Name","Shared Hit Blocks") if k in plan}
    for child in plan.get("Plans",[]):
        node=scan(child)
        if node:
            return node


def diagnose():
    b.db=b.connect()
    b.ensure()
    b.rows("set default_transaction_read_only=on")
    tenant,task=b.rows("select tenant_id::text,id::text from tasks where status='succeeded' order by created_at limit 1")[0]
    # Use the exact select list and joins, substituting placeholders only.
    root=b.BASE.parent.parent
    source=(root/'backend/internal/repository/order/query.go').read_text()
    fields=next(re.search(r"const TaskFields = `(.*?)`",p.read_text(),re.S)[1]
                for p in (root/'backend/internal/infrastructure/postgres').glob('*.go')
                if 'const TaskFields =' in p.read_text())
    tail=re.search(r'postgres\.TaskFields\s*\+\s*`([^`]+)`',source,re.S)[1]
    assert 'taskProjection+` and t.id=$2::uuid`' in source
    original='select '+fields+tail+" and ($2::text='' or t.id::text=$2) order by t.created_at desc limit 100"
    proposed='select '+fields+tail+' and t.id=$2::uuid'
    def explain(q):
        text=q.replace('$1','%(tenant)s').replace('$2','%(order)s')
        return b.value("explain (analyze,buffers,format json) "+text,dict(tenant=tenant,order=task))[0]
    results={'orders':b.value("select count(*) from tasks"),'variants':{}}
    for name,q in [('text',original),('uuid',proposed)]:
        plan=explain(q)
        timings=[explain(q)['Execution Time'] for _ in range(25)]
        results['variants'][name]=dict(scan=scan(plan['Plan']),median_ms=statistics.median(timings))
    results['deadlocks']=b.value("select deadlocks from pg_stat_database where datname=current_database()")
    results['api_replicas']=b.rows(
                  "select application_name,count(*) from pg_stat_activity where application_name like 'bench-api%' group by application_name")
    print(results,flush=True)
    b.save('query-plan',results)


if __name__=='__main__':
    diagnose()
