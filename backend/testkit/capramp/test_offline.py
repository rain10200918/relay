"""No sockets or database. Build synthetic receipts/events in temporary dirs."""
from decimal import Decimal
import gzip
from hashlib import sha256
import json
from pathlib import Path
import sys
import tempfile
import unittest
from unittest.mock import patch

sys.path.insert(0, str(Path(__file__).resolve().parents[3] / "scripts"))
import cap_receipt
import recompute


class Receipt(unittest.TestCase):
    def test_key_wire_and_quote(self):
        with tempfile.TemporaryDirectory() as temp:
            root = Path(temp).resolve()
            with patch.object(cap_receipt, "STATE", root):
                self.check_station(root)

    def check_station(self, root):
        station = dict(code="STC-01", key="0" * 64, port=12701,
                       extra=[dict(alias="K-01-02", key="1" * 64)])
        tenant = dict(name="T01", key="2" * 64)
        lab = dict(stations=[station], wall=True, tenants=[tenant])
        directory = root / "station-12701"
        (directory / "receipts").mkdir(parents=True)
        (directory / "station.json").write_text(json.dumps(station))
        for alias, cred in (("K-01", station), ("K-01-02", station["extra"][0])):
            account = sha256(cred["key"].encode()).digest()
            client_id = "00000000-0000-0000-0000-000000000002"
            remote = "local_" + sha256(account + client_id.encode()).hexdigest()[:32]
            rec = dict(ID=remote, Media="video", Model="fixture", Scenario="timeout",
                       AccountHash=account.hex(), WireHash="4" * 64, SampleHash="3" * 64,
                       Beans=55, Count=1, Polls=0, ReadyAt=999999999999)
            data = json.dumps(rec, separators=(",", ":")).replace(":55,", ":55.000,")
            path = directory / "receipts" / (remote + ".json")
            checksum = sha256(data.encode()).hexdigest()
            path.write_text('{"Version":1,"Record":' + data + ',"Checksum":"' + checksum + '"}')
            row = dict(code=station["code"], tenant="T01", alias=alias, client_id=client_id,
                       tenant_hash=sha256(tenant["key"].encode()).hexdigest(),
                       secret_ref="mock://isolated" + ("" if alias == "K-01" else "/STC-01/K-01-02"),
                       upstream_model="fixture", wire_digest="4" * 64, beans=Decimal("55"))
            self.assertEqual(cap_receipt.verify(row, lab, "3" * 64),
                             (remote, "mock:capacity:receipt:" + checksum))
            for bad in (dict(wire_digest="x"), dict(tenant_hash="x"), dict(client_id="x"),
                        dict(beans=Decimal("54")), dict(upstream_model="other"), dict(secret_ref="x")):
                with self.assertRaises(cap_receipt.Mismatch):
                    cap_receipt.verify({**row, **bad}, lab, "3" * 64)
            path.write_text(path.read_text().replace('"timeout"', '"429"'))
            with self.assertRaisesRegex(cap_receipt.Mismatch, "snapshot_checksum"):
                cap_receipt.verify(row, lab, "3" * 64)


class Audit(unittest.TestCase):
    def test_query_bucket(self):
        spec = dict(duration_ns=10**9, duration_s=1, max_lag_us=2_000_000, pacing="bounded",
                    query_burst=3, query={"target_qps": 25}, create={"target_qps": 25},
                    max_creates=0, cancel_cap=0)

        def check(op, starts, **args):
            schedule = recompute.Schedule(op, {**spec, **args})
            # Responses need not arrive in the same order as the starts.
            for i in reversed(range(len(starts))):
                schedule.add(dict(seq=i, due_us=i * 40_000, start_us=starts[i]))

        check("query", [250_000] * 3 + [282_000, 314_000])
        for starts in ([250_000] * 4, [250_000] * 3 + [281_999], [2_000_000]):
            with self.assertRaises(ValueError):
                check("query", starts)
        with self.assertRaises(ValueError):
            check("create", [250_000] * 2)
        for size in (0, 1, 5):
            with self.assertRaises(ValueError):
                check("query", [250_000] * 2, query_burst=size)

    def test_bounded_schedule(self):
        lines = ["op,seq,due_us,start_us,end_us,latency_us,target,tenant,task,code,error,state,model,seconds,wall,fault",
                 "create,1,500000,1050000,1050500,500,0,2,0,202,,queued,seedance-2.6,15,0,off",
                 "create,0,0,650000,1080000,430000,0,1,1,202,,queued,seedance-2.6,15,0,off"]
        empty = dict(planned=0,unprocessed=0,missed=0,late_100ms=0,post_window_sent=0,target_qps=0,
                     sent=0,scheduled=0,ok=0,window_ok=0,dropped=0,skipped={},states={},errors={},status={},
                     ok_qps=0,window_ok_qps=0,error_pct=0,start_lag_p95_ms=0,start_lag_p99_ms=0,
                     start_lag_max_ms=0,**{f"{k}p{p}_ms":0 for k in ("","ok_","planned_") for p in (50,95,99)})
        create = dict(empty,planned=2,late_100ms=2,post_window_sent=1,target_qps=2,sent=2,scheduled=2,ok=2,
                      states={"queued":2},status={"202":2},ok_qps=2/1.08,start_lag_p95_ms=650,
                      start_lag_p99_ms=650,start_lag_max_ms=650,p50_ms=.5,p95_ms=430,p99_ms=430,
                      ok_p50_ms=.5,ok_p95_ms=430,ok_p99_ms=430,planned_p50_ms=550.5,planned_p95_ms=1080,
                      planned_p99_ms=1080)
        report = dict(duration_s=1,duration_ns=10**9,elapsed_s=1.08,pacing="bounded",max_lag_us=2_000_000,
                      max_creates=0,cancel_cap=0,timing_version=2,interrupted=False,
                      create=create,query=empty,cancel=empty)
        with tempfile.TemporaryDirectory() as temp:
            folder = Path(temp)
            summary = folder / "summary.json"
            csv = folder / "events.csv"
            summary.write_text(json.dumps(report))
            csv.write_text("\n".join(lines)+"\n")
            self.assertTrue(recompute.check(folder)["passed"])
            create["late_100ms"] = 0
            summary.write_text(json.dumps(report))
            self.assertEqual(recompute.check(folder)["mismatches"],["create.late_100ms"])
            for edited in [lines[:2],lines+[lines[1]], [lines[0],lines[1].replace("500000,","510000,"),lines[2]],
                           [lines[0],lines[1].replace("1050000,1050500","1000000,1000500"),lines[2]]]:
                csv.write_text("\n".join(edited)+"\n")
                with self.assertRaises(ValueError):
                    recompute.check(folder)

    def test_recompute_and_bad_summary(self):
        lines = ["op,seq,due_us,start_us,end_us,latency_us,target,tenant,task,code,error,state,model,seconds,wall,fault",
                 "create,0,0,1,2000,1999,0,10,0,202,,queued,seedance-2.6,15,0,off",
                 "create,1,20000,-1,-1,-1,-1,-1,-1,0,client_busy,,,0,0,",
                 "query,0,20000,20200,20900,700,0,10,0,503,busy,,,0,0,"]
        empty = dict(sent=0, scheduled=0, ok=0, window_ok=0, dropped=0, skipped={}, states={},
                     errors={}, status={}, ok_qps=0, window_ok_qps=0, p50_ms=0, p95_ms=0, p99_ms=0,
                     ok_p50_ms=0, ok_p95_ms=0, ok_p99_ms=0, start_lag_p95_ms=0, start_lag_p99_ms=0,
                     error_pct=0)
        create = dict(empty, sent=1, scheduled=2, ok=1, window_ok=1, dropped=1, skipped={"client_busy": 1},
                      states={"queued": 1}, status={"202": 1}, ok_qps=1, window_ok_qps=1, p50_ms=1.999,
                      p95_ms=1.999, p99_ms=1.999, ok_p50_ms=1.999, ok_p95_ms=1.999, ok_p99_ms=1.999,
                      start_lag_p95_ms=.001, start_lag_p99_ms=.001)
        query = dict(empty, sent=1, scheduled=1, status={"503": 1}, errors={"busy": 1}, p50_ms=.7,
                     p95_ms=.7, p99_ms=.7, start_lag_p95_ms=.2, start_lag_p99_ms=.2, error_pct=100)
        report = dict(duration_s=1, elapsed_s=1, cancel=empty, create=create, query=query)
        with tempfile.TemporaryDirectory() as temp:
            folder = Path(temp)
            summary = folder / "summary.json"
            summary.write_text(json.dumps(report))
            with gzip.open(folder / "events.csv.gz", "wt") as stream:
                stream.write("\n".join(lines) + "\n")
            self.assertTrue(recompute.check(folder)["passed"])
            report["create"]["p95_ms"] = .1
            summary.write_text(json.dumps(report))
            self.assertEqual(recompute.check(folder)["mismatches"], ["create.p95_ms"])


if __name__ == "__main__":
    unittest.main()
