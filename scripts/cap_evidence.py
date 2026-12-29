"""Compare terminal DB facts with independent simulator snapshots. No credentials or bytes exported."""
from cap_watch import *
import csv, gzip, hashlib
from collections import Counter

def evidence(c, folder, state=STATE):
    receipts={}
    duplicates=0
    for f in state.glob('station-*/receipts/local_*.json'):
        r=read(f)['Record']
        ident=r['ID']
        duplicates+=ident in receipts
        receipts[ident]=(int(r['Polls']),r.get('Scenario') or 'default')
    for f in state.glob('station-*/pokoo-receipts/*.json'):
        for r in read(f)['Data']['Tasks'].values():
            ident=r['id']
            duplicates+=ident in receipts
            receipts[ident]=(int(r['polls']),r['scenario'] or 'default')
    rows=query(c,"""select t.idem_key as client,n.name as tenant,t.status,t.created_at,t.terminal_at,
       h.amount_mu as held_mu,h.captured_mu as charged_mu,a.attempt_no,a.state,a.upstream_id,
       a.sent_at,a.finished_at,ch.code as station,ac.alias as credential,v.upstream_model,
       f.net_mu as purchase_mu,d.tries,a.id::text as attempt,
       (t.params->>'duration')::int as seconds,
       (select count(*) from wallet_entries where task_id=t.id and kind='hold') as freezes,
       (select count(*) from wallet_entries where task_id=t.id and kind='capture') as captures,
       (select count(*) from wallet_entries where task_id=t.id and kind='release') as releases,
       (select coalesce(sum(delta_available_mu),0) from wallet_entries where task_id=t.id and kind='release') as released_mu,
       (select coalesce(sum(amount_mu),0) from wallet_entries where task_id=t.id and kind='capture') as debited_mu,
       (select coalesce(sum(delta_mu),0) from purchase_entries where attempt_id=a.id) as purchase_journal_mu,
       (select sum(net_mu) from native_facts where attempt_id=a.id and kind='bill') as invoice_mu
       from tasks t join tenants n on n.id=t.tenant_id join holds h on h.task_id=t.id
       left join attempts a on a.task_id=t.id left join accounts ac on ac.id=a.account_id
       left join channels ch on ch.id=ac.channel_id left join route_versions v on v.id=a.version_id
       left join funding_holds f on f.attempt_id=a.id left join app_delivery d on d.attempt_id=a.id
       order by t.created_at,t.id,a.attempt_no""")
    remote=Counter(row['upstream_id'] for row in rows if row['upstream_id'])
    proof=dict(remote=len(receipts),attached=len(remote),orphan=len(receipts.keys()-remote.keys()),
        missing=len(remote.keys()-receipts.keys()),duplicates=duplicates+sum(v-1 for v in remote.values()),
        polls=sum(v[0] for v in receipts.values()),scenarios=Counter(v[1] for v in receipts.values()))
    put(folder/'receipts.json',proof)
    if rows and remote:
        cool=query(c,"""with all_polls as (
          select attempt_id,code,at,lead(at) over(partition by attempt_id order by at,event_id) as next_at
          from app_channel_events where stage='poll')
          select code,count(*) n,count(next_at) resumed,min(extract(epoch from next_at-at))::float8 min_s
          from all_polls where code like '%%RATE_LIMITED' group by 1""")
        put(folder/'cooldown.json',cool)
    if rows:
        with gzip.open(folder/'orders.csv.gz','wt',newline='') as out:
            writer=csv.DictWriter(out,fieldnames=list(rows[0])+['polls','scenario'])
            writer.writeheader()
            for row in rows:
                ident=row['upstream_id']
                row['polls'],row['scenario']=receipts.get(ident,('',''))
                if ident:row['upstream_id']=hashlib.sha256(ident.encode()).hexdigest()[:24]
                writer.writerow(row)
    assert not any(proof[k] for k in ['orphan','missing','duplicates']),proof
    return proof

def historical(name):
    assert re.fullmatch(r'[a-z][a-z0-9_-]{1,32}',name)
    c=psycopg2.connect(host='127.0.0.1',port=58439,user='relay',dbname='cp_save_'+name.replace('-','_'),
         password=(BASE/'pgpass').read_text().strip(),connect_timeout=4,options='-c search_path=relay,pg_catalog -c default_transaction_read_only=on')
    try:return evidence(c,RESULT/name,BASE/'archives'/name)
    finally:c.close()

