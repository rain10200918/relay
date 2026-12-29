#!/usr/bin/env bash
# 在独立、空白的本机 PostgreSQL 测试数据库中执行，脚本全程一个事务，最终回滚。
set -euo pipefail
cd "$(dirname "$0")"
[[ "${PGHOST:-}" == /* && "${PGDATABASE:-}" =~ ^relay_(check|test)_ ]] || {
 echo 'Set PGHOST to the test socket and PGDATABASE to an empty relay_test_* database.' >&2; exit 1
}
{
 echo 'BEGIN;'
 for f in ../db/{0[1-9],1[0-9],2[0-2]}_*.sql; do
   sed -e '/^BEGIN;$/d' -e '/^COMMIT;$/d' "$f"
 done
 cat <<'SQL'
SET LOCAL search_path=relay,pg_catalog;
\set star `cat ../db/catalog.json`
\set pokoo `cat ../internal/pokoodata/catalog.json`
SELECT init_local(:'star'::jsonb,sha256(uuid_send(gen_random_uuid())),'file://local','files');
SELECT init_pokoo_local(:'pokoo'::jsonb,24);
SELECT admit_local(k.tenant_id,k.id,'inflight',m.id,'video',
 '{"prompt":"before","resolution":"720p","duration":5}',8000000)
 FROM models m CROSS JOIN api_keys k WHERE m.code='pokoo-seedance-2.6';
UPDATE routes SET state='paused' WHERE lane='KOKO-seedance-2.5-full';
SQL
 sed -e '/^BEGIN;$/d' -e '/^COMMIT;$/d' ../db/23_*.sql
 cat <<'SQL'
SELECT init_pokoo_local(:'pokoo'::jsonb,24);
DO $test$
DECLARE t tasks%ROWTYPE; tid uuid; v uuid; new_id uuid; aid uuid;
BEGIN
 SELECT * INTO STRICT t FROM tasks WHERE idem_key='inflight';
 IF (SELECT count(*) FROM models WHERE listed)<>4 OR (SELECT count(*) FROM funding_pools)<>2
   OR (SELECT count(*) FROM routes r JOIN models m ON m.id=r.model_id WHERE m.listed)<>9
   OR (SELECT count(*) FROM models WHERE code LIKE 'pokoo-%' AND listed)<>0
   OR EXISTS(SELECT FROM routes WHERE lane='KOKO-seedance-2.5-full' AND state='active')
   OR (SELECT count(*) FROM routes WHERE state='active' AND lane='KOKO-happywan-FLQZ-720p')<>1
 THEN RAISE EXCEPTION 'missing or duplicate contracts, legacy pause lost'; END IF;
 IF admit_local(t.tenant_id,t.key_id,t.idem_key,t.model_id,'video',t.params,8000000) IS DISTINCT FROM t.id
    OR admit_local(t.tenant_id,t.key_id,'new-alias',t.model_id,'video',t.params,8000000) IS NOT NULL
    OR (SELECT held_mu FROM wallets WHERE tenant_id=t.tenant_id)<>8000000
 THEN RAISE EXCEPTION 'replay or old alias freeze'; END IF;
 SELECT current_version INTO STRICT v FROM routes WHERE model_id=t.model_id AND state='active';
 aid:=reserve_dispatch(t.id,v,6000000,repeat('a',64));
 IF aid IS NULL THEN RAISE EXCEPTION 'legacy in-flight order lost'; END IF;
 SELECT id INTO STRICT new_id FROM models WHERE code='seedance-2.6';
 tid:=admit_local(t.tenant_id,t.key_id,'new-product',new_id,'video',t.params,8000000);
 IF tid IS NULL OR (SELECT amount_mu FROM holds WHERE task_id=tid)<>2500000
  OR (SELECT held_mu FROM wallets WHERE tenant_id=t.tenant_id)<>10500000
  OR EXISTS(SELECT FROM wallet_drift) OR EXISTS(SELECT FROM funding_drift)
 THEN RAISE EXCEPTION 'new sale did not use unified contract'; END IF;
 RAISE NOTICE 'PASS 22 to 23 migration, legacy replay, in-flight capacity, disabled lane, unified price';
END $test$;
SET CONSTRAINTS ALL IMMEDIATE;
ROLLBACK;
SQL
} | psql -X -q -v ON_ERROR_STOP=1 -o /dev/null
