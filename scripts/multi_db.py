"""Seed and independently reconcile the loopback multi-tenant Seedance experiment."""
import hashlib
from pathlib import Path

from psycopg2.extras import Json

ROOT = Path(__file__).resolve().parents[1]
FIXTURES = ROOT / 'backend' / 'testkit' / 'multi'


def _public(lab):
    # Do not pass customer secrets or upstream keys to SQL, even in the lab.
    sites = [{k: s[k] for k in ('code', 'limit', 'second', 'fixed')} for s in lab['stations']]
    tenants = [{'name': t['name'], 'digest': hashlib.sha256(t['key'].encode()).hexdigest()}
               for t in lab['tenants']]
    if not sites or not tenants or sites[0]['code'] != 'STC-01':
        raise ValueError('missing initial station or customer')
    if (sites[0]['second'], sites[0]['fixed']) != (3.5, 55):
        raise ValueError('STC-01 must match the installed catalog')
    if any(not isinstance(s['limit'], int) or min(s['limit'], s['fixed']) <= 0 or (s['second'] <= 0 and s['code']!='POK-02') for s in sites):
        raise ValueError('invalid station parameters')
    for ids in ([x['name'] for x in tenants], [x['code'] for x in sites],
                [x['port'] for x in lab['stations']],
                [x['key'] for x in lab['stations'] + lab['tenants']]):
        if len(ids) != len(set(ids)) or not all(ids):
            raise ValueError('duplicate or empty lab identity')
    return {'tenants': tenants, 'stations': sites}


def seed(conn, lab):
    """Install all additional customer and station bindings atomically, once per new lab."""
    params = _public(lab)
    if not conn.autocommit or not conn.info.host.startswith('/'):
        raise ValueError('requires an idle, autocommit connection to a private Unix socket')
    with conn, conn.cursor() as cur:
        cur.execute('set local search_path=relay,pg_catalog')
        stars=dict(params,stations=[s for s in params['stations'] if s['code']!='POK-02'])
        cur.execute("select set_config('relay.lab_config',%s,true)", (Json(stars),))
        cur.execute((FIXTURES / 'seed.sql').read_text())
        if len(stars['stations'])!=len(params['stations']):
            cur.execute("select set_config('relay.lab_config',%s,true)", (Json(params),))
            fixture=(ROOT/'backend/internal/pokoodata/catalog.json').read_text()
            cur.execute("select set_config('relay.pokoo_catalog',%s,true)",(fixture,))
            cur.execute((FIXTURES/'pokoo.sql').read_text())
        else:
            # Mixed-provider admission comes from migration 23 (capabilities + margin).
            cur.execute((FIXTURES / 'admit.sql').read_text())
        if lab.get('adaptive'):
            for site in lab['stations']:
                cur.execute("""select c.scope_id from provider_credentials c join accounts a on a.id=c.account_id
                    join channels ch on ch.id=a.channel_id where ch.code=%s and a.alias=%s""",
                    (site['code'],'K-'+site['code'][4:]))
                scope,=cur.fetchone()
                for extra in site.get('extra',[]):
                    funds=10_000_000_000 if extra['wallet']=='dedicated' else None
                    cur.execute("select add_starcreate_key(%s,%s,%s,%s,%s,%s)",
                        (scope,extra['alias'],'mock://isolated/'+site['code']+'/'+extra['alias'],
                         site['limit'],extra['wallet'],funds))
                cur.execute("select set_scope_capacity(%s,%s)",(scope,site['limit']))
        if lab.get('policy'):
            cur.execute((FIXTURES / 'turn.sql').read_text())


def audit(conn, lab):
    """Cross-check the drained Seedance lab in one snapshot. All money fields are integer micro-yuan."""
    with conn.cursor() as cur:
        cur.execute(Path(__file__).with_name('multi_audit.sql').read_text(), (Json(_public(lab)),))
        return cur.fetchone()[0]
