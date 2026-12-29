"""Reconcile the StarCreate simulator's [timeout] fault in relay_cap only.

Run with --prefix <capramp prefix> to verify the lab's durable upstream
records. Repeat with --apply to deliver a late acceptance through the
existing dispatch state machine. No HTTP, submit retries, terminal states
or money writes. A missing or conflicting record stays open for review.
The output is suitable for the benchmark evidence directory.
"""
import argparse
from contextlib import closing
from decimal import Decimal
from hashlib import sha256
import json
from pathlib import Path
import re
import sys

ROOT = Path(__file__).resolve().parents[1]
BASE = ROOT / ".run/cp"
STATE = BASE / ".run"
EVENT = "capacity:late-accept"

CANDIDATES = """
select a.id::text, t.idem_key from attempts a
join tasks t on t.id=a.task_id
join accounts ac on ac.id=a.account_id join channels ch on ch.id=ac.channel_id
where ch.adapter='starcreate' and a.state='unknown' and a.upstream_id is null
and strpos(t.params->>'prompt','[timeout]')>0 and starts_with(t.idem_key,%s)
order by t.created_at
"""

# A consumed permit identifies one dispatch. Cross-check its sealed request,
# quote and account against the original attempt, not today's active routes.
IDENTITY = """
select a.id::text attempt, t.id::text task, nc.id::text case_id,
       a.submit_ref::text client_id, t.idem_key, n.name tenant,
       encode(k.key_digest,'hex') tenant_hash, ac.alias, ac.secret_ref, ch.code,
       v.upstream_model, pr.wire_digest, (q.detail->>'amount')::numeric beans
from attempts a join tasks t on t.id=a.task_id
join tenants n on n.id=t.tenant_id
join api_keys k on k.id=t.key_id and k.tenant_id=n.id
join accounts ac on ac.id=a.account_id join channels ch on ch.id=ac.channel_id
join dispatch_tickets d on d.attempt_id=a.id and d.consumed_at=a.sent_at and d.revoked_at is null
join provider_requests pr on pr.attempt_id=a.id and pr.template_digest=d.request_digest
join native_quotes q on q.attempt_id=a.id and q.account_id=ac.id and q.cap_mu=a.estimate_mu
join route_versions v on v.id=a.version_id and v.price_id=q.price_id
join provider_bindings b on b.version_id=v.id
join provider_credentials cr on cr.id=b.credential_id and cr.account_id=ac.id and cr.scope_id=b.scope_id
join provider_scopes sc on sc.id=b.scope_id
join purchase_accounts pa on pa.account_id=ac.id and pa.pool_id=sc.shared_pool
join funding_holds f on f.attempt_id=a.id and f.pool_id=pa.pool_id and f.cap_mu=q.cap_mu
join holds h on h.task_id=t.id
join dispatch_evidence e on e.attempt_id=a.id and e.event_key='submit'
join exception_cases nc on nc.task_id=t.id and nc.attempt_id=a.id
where a.id=%s and t.idem_key=%s and ch.adapter='starcreate' and sc.provider_code='starcreate'
  and a.provider_scope='provider/'||sc.id and q.detail->>'currency'='HAPPY_BEANS'
  and strpos(t.params->>'prompt','[timeout]')>0
  and e.outcome='unknown' and e.upstream_id is null and not e.retryable
  and a.state='unknown' and a.upstream_id is null and a.finished_at is null
  and t.status='confirming' and t.terminal_at is null and t.cancel_requested_at is null
  and t.deadline>clock_timestamp() and f.state='open' and h.state='open'
  and nc.reason='no_provider_id' and nc.owner='provider_ops' and nc.closed_at is null
"""


class Mismatch(Exception):
    """Only static, non-sensitive reasons are passed to this exception."""


def require(condition, reason):
    if not condition:
        raise Mismatch(reason)


def read(path, limit):
    require(path.resolve() == path and path.is_file(), "missing_or_unsafe_fixture")
    with path.open("rb") as fp:
        data = fp.read(limit + 1)
    require(0 < len(data) <= limit, "fixture_size")
    return data


def unique(pairs):
    obj = dict(pairs)
    require(len(obj) == len(pairs), "duplicate_field")
    return obj


def snapshot(data):
    # Go's json.Number preserves decimal spelling, even trailing zeroes. Hash
    # the original bytes of Record, not a Python reserialization of its price.
    prefix = '{"Version":1,"Record":'
    raw = data.decode("utf-8")
    require(raw.startswith(prefix), "snapshot_format")
    decoder = json.JSONDecoder(parse_float=Decimal, object_pairs_hook=unique)
    record, end = decoder.raw_decode(raw, len(prefix))
    digest = sha256(raw[len(prefix):end].encode()).hexdigest()
    require(raw[end:] == ',"Checksum":"' + digest + '"}', "snapshot_checksum")
    require(isinstance(record, dict), "snapshot_record")
    return record, digest


def fixture_hash(key):
    require(isinstance(key, str) and re.fullmatch("[0-9a-f]{64}", key), "non_fixture_key")
    return sha256(key.encode()).digest()


def verify(row, lab, sample, expired=False):
    tenant = [t for t in lab["tenants"] if t["name"] == row["tenant"]]
    require(len(tenant) == 1 and fixture_hash(tenant[0]["key"]).hex() == row["tenant_hash"], "tenant_identity")
    code = row["code"]
    stations = [s for s in lab["stations"] if s["code"] == code]
    require(len(stations) == 1 and re.fullmatch("STC-[0-9]{2}", code), "station_identity")
    station = stations[0]
    port = station["port"]
    require(type(port) is int and 12701 <= port <= 12800, "station_port")
    base = STATE / f"station-{port}"
    require(json.loads(read(base / "station.json", 65536), object_pairs_hook=unique) == station,
            "station_file")
    alias = row["alias"]
    primary = "K-" + code[4:]
    credentials = [dict(alias=primary, key=station["key"]), *station.get("extra", [])]
    keys = [entry["key"] for entry in credentials if entry["alias"] == alias]
    ref = "mock://isolated"
    if code != "STC-01" or alias != primary:
        ref += "/" + code
    if alias != primary:
        ref += "/" + alias
    require(len(keys) == 1 and row["secret_ref"] == ref, "key_binding")
    account = fixture_hash(keys[0])
    # Same identity function as starcreate.mockServer.submit. The client
    # request was sealed by the original worker before the permit was spent.
    remote = "local_" + sha256(account + row["client_id"].encode()).hexdigest()[:32]
    rec, digest = snapshot(read(base / "receipts" / (remote + ".json"), 8192))
    require(rec["ID"] == remote and rec["AccountHash"] == account.hex(), "upstream_identity")
    require(rec["WireHash"] == row["wire_digest"], "wire_digest")
    require(rec["Media"] == "video" and rec["Model"] == row["upstream_model"]
            and rec["SampleHash"] == sample, "media_or_model")
    require(type(rec["Beans"]) in (Decimal, int) and rec["Beans"] == row["beans"], "quote_mismatch")
    require(rec["Scenario"] == ("" if expired else "timeout") and rec["Count"] == 1 and rec["Polls"] == 0
            and bool(rec.get("ReadyAt", 0)) == lab["wall"], "not_initial_timeout")
    return remote, "mock:capacity:receipt:" + digest


def attach(cur, row, remote, evidence):
    cur.execute("select converge_dispatch(%s,%s,'accepted',%s,%s,false) as state",
                (row["attempt"], EVENT, evidence, remote))
    require(cur.fetchone()["state"] == "accepted", "not_accepted")
    # Close only this missing-ID case once accepted and the normal verify
    # job has been durably scheduled. Both effects commit together.
    cur.execute("""
        update exception_cases c set closed_at=clock_timestamp(),
         reviewer='capacity_fixture_verifier', evidence_ref=%s
        from attempts a join tasks t on t.id=a.task_id
        where c.id=%s and c.task_id=t.id and c.attempt_id=a.id
         and c.reason='no_provider_id' and c.owner='provider_ops' and c.closed_at is null
         and a.id=%s and a.state='accepted' and a.upstream_id=%s and t.status='processing'
         and exists(select from jobs j where j.attempt_id=a.id and j.kind='verify' and j.done_at is null)
        """, (evidence, row["case_id"], row["attempt"], remote))
    require(cur.rowcount == 1, "verify_job_or_exception")


def run(args):
    import psycopg2
    from psycopg2.extras import RealDictCursor
    lab = json.loads(read(STATE / "lab.json", 8 << 20), object_pairs_hook=unique)
    sample = sha256((ROOT / "backend/testdata/mock.mp4").read_bytes()).hexdigest()
    password = read(BASE / "pgpass", 4096).decode().strip()
    require(password, "missing_password")
    db = psycopg2.connect(dbname="relay_cap", user="relay", host="127.0.0.1",
                          hostaddr="127.0.0.1", port=58439, password=password,
                          sslmode="disable", connect_timeout=5,
                          application_name="capacity-receipt", cursor_factory=RealDictCursor,
                          options="-c search_path=pg_catalog,relay -c statement_timeout=5000 -c lock_timeout=1000")
    report = dict(prefix=args.prefix, apply=args.apply, matched=0, verified=0, attached=0, rejected=[])
    candidates,identity=CANDIDATES,IDENTITY
    if args.expired_submit:
        require(re.fullmatch(r"(steady-rate[2345]|lower-rate[123]|confirm-rate3|safe-rate2)",args.prefix) and lab["wall"],
                "fixed_duration_fixture_only")
        if (STATE/"manager.sock").exists():
            require(args.drain and not (ROOT/".run/cp/results"/args.prefix.split("-")[0]/"audit.json").exists(),
                    "explicit_drain_only")
        candidates=candidates.replace("strpos(t.params->>'prompt','[timeout]')>0", "strpos(t.params->>'prompt','[timeout]')=0")
        identity=identity.replace("strpos(t.params->>'prompt','[timeout]')>0", "strpos(t.params->>'prompt','[timeout]')=0")
        identity=identity.replace("join dispatch_evidence e on e.attempt_id=a.id and e.event_key='submit'", "")
        identity=identity.replace("e.outcome='unknown' and e.upstream_id is null and not e.retryable",
            "a.sent_at < now()-interval '35 seconds' and not exists(select from dispatch_evidence e where e.attempt_id=a.id)")
        report['mode']='drain-expired-submit' if args.drain else 'stopped-expired-submit'
    with closing(db):
        db.set_session(readonly=not args.apply)
        with db, db.cursor() as cur:
            cur.execute("select current_database()='relay_cap' and current_user='relay' as valid")
            require(cur.fetchone()["valid"], "database_identity")
            if args.drain:
                require(args.expired_submit, "need_expired_submit_mode")
                name=args.prefix.split("-")[0]
                last={'steady':'rate5','safe':'rate2'}.get(name,'rate3')
                summary=json.loads(read(BASE/'results'/name/last/'http/summary.json',1<<20))
                require(not summary["interrupted"] and summary["wall"]==300, "sender_not_finished")
                cur.execute("""select not exists(select from tasks t where t.terminal_at is null and
                    not exists (select from attempts a where a.task_id=t.id and a.state='unknown'
                        and a.upstream_id is null)) as drained""")
                require(cur.fetchone()["drained"], "other_tasks_running")
            cur.execute(candidates, (args.prefix + "-",))
            items = [r for r in cur.fetchall()
                     if re.fullmatch(r"[0-9]+", r["idem_key"][len(args.prefix) + 1:])]
        report["matched"] = len(items)
        for item in items:
            try:
                with db, db.cursor() as cur:
                    # Lock the task first, just as converge_dispatch does. Dry
                    # runs use read-only transactions and take no row locks.
                    cur.execute(identity + (" for update of t" if args.apply else ""),
                                (item["id"], item["idem_key"]))
                    rows = cur.fetchall()
                    require(len(rows) == 1, "not_eligible_or_already_handled")
                    remote, evidence = verify(rows[0], lab, sample, args.expired_submit)
                    report["verified"] += 1
                    if args.apply:
                        attach(cur, rows[0], remote, evidence)
                if args.apply:
                    report["attached"] += 1
            except (Mismatch, ValueError, OSError, KeyError, TypeError, psycopg2.Error) as err:
                reason = str(err) if isinstance(err, Mismatch) else type(err).__name__
                report["rejected"].append(dict(order=item["idem_key"], reason=reason))
    print(json.dumps(report, sort_keys=True))
    return 1 if report["rejected"] else 0


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--prefix", required=True)
    parser.add_argument("--apply", action="store_true")
    parser.add_argument("--expired-submit",action="store_true",
        help="stopped fixed-duration simulator only. Recover consumed tickets with no dispatch evidence from a matching durable receipt")
    parser.add_argument("--drain",action="store_true",
        help="allow evidence recovery after last sender finished if only unknown cases remain")
    options = parser.parse_args()
    if not re.fullmatch("[a-zA-Z0-9_.:-]{1,80}", options.prefix):
        parser.error("invalid capramp prefix")
    try:
        sys.exit(run(options))
    except Exception as error:
        # Connection errors may include a connection string. Do not print it.
        print(json.dumps({"error": str(error) if isinstance(error, Mismatch) else type(error).__name__}),
              file=sys.stderr)
        sys.exit(2)
