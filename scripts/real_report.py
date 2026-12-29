"""Recompute the long-running simulator report from sanitized evidence, offline."""
import argparse
from collections import Counter
from datetime import datetime
import json
import math
from pathlib import Path

POLICIES = ("cost", "speed", "balanced")
LABS = {"before": "ml", "after": "mz"}
PILOT = {"before": "ml", "after": "mn"}
ROOT = Path(__file__).resolve().parents[1]
SITES = ("STC-01", "POK-02")
# Independent test prices. Flat fee plus requested seconds * variable fee.
CONTRACTS = {
    "SEEDANCE_26_V3": (0,"seedance-2.6",550000,0),
    "SEEDANCE_26_SECONDS": (0,"seedance-2.6",0,35000),
    "SEEDANCE_25_PER_SECOND": (0,"seedance-2.5",0,39600),
    "WAN_HAPPYWAN_45_PRIME": (0,"happywan",400000,0),
    "WAN_HAPPYWAN_SECONDS": (0,"happywan",0,20000),
    "KOKO-seedance-2.6": (1,"seedance-2.6",6000000,0),
    "KOKO-seedance-2.5-full": (1,"seedance-2.5",5300000,0),
    "KOKO-happywan-FLQZ-720p": (1,"happywan",5500000,0)
}


def read(path):
    return json.loads(path.read_text())


def stats(samples):
    values = sorted(samples)
    if not values:
        return {"n": 0}
    def p(percent):
        return round(values[math.ceil(len(values) * percent / 100) - 1], 3)
    return dict(n=len(values), mean=round(sum(values)/len(values), 3),
                p50=p(50), p95=p(95), maximum=p(100))


def worker_errors(root, start, elapsed):
    # Include the two boundary seconds, never use the number of lines as a
    # count of distinct incidents. No worker logs are needed in the export.
    origin = datetime.fromisoformat(start).astimezone().replace(tzinfo=None)
    result = Counter()
    for i in (1, 2):
        for line in (root / ".run" / f"worker{i}.log").read_text().splitlines():
            if "/redis/redis.sock: i/o timeout" not in line:
                continue
            _, day, t, stage, _ = line.split(maxsplit=4)
            stamp = datetime.strptime(day+" "+t, "%Y/%m/%d %H:%M:%S")
            if -1 < (stamp-origin).total_seconds() <= elapsed:
                result[stage.rstrip(":")] += 1
    return dict(result)


def read_lab(root, policy, version, capture):
    data = root / "metrics"
    scenario = read(data / "scenario.json")
    v = read(data / "verified.json")
    h = read(data / "http.json")
    ledger = read(data / "ledger.json")["global"]
    counters = read(data / "redis.json")
    orders = sorted(read(data / "orders.json"), key=lambda row: row["i"])
    series = read(data / "series.json")
    assert series[-1]["states"] == {"succeeded":138,"failed":6}
    assert all(a["t"] <= b["t"] for a,b in zip(series,series[1:]))
    profile = {"ml": "base_", "mn": "next_", "mz": "last_"}[root.name[:2]]
    assert v["profile"] == scenario["profile"] == profile+policy
    assert (profile == "base_") == (version == "before")
    assert v["strategy"] == scenario["strategy"] == policy
    assert (scenario["tenants"], scenario["rounds"], scenario["duration"], scenario["initial"],
            scenario["per_wave"], scenario["every_s"]) == (8,3,330,24,8,30)
    assert len(orders) == v["orders"] == ledger["orders"] == h["unique"] == 144
    assert h["counts"]["submit:202"] == 288 and h["counts"]["conflict:409"] == h["counts"]["foreign:404"] == 8
    assert v["delivered"] == 138 and v["failed"] == 6 and v["limited"] == 4 and v["min_retry_s"] >= 2
    assert not any(v[k] for k in ("duplicate_captures","duplicate_acceptances","customer_held_mu",
                                   "supplier_held_mu","pending","drift_mu","deadlocks"))
    assert not any(n for k,n in ledger["customer"].items() if k != "available_mu")
    assert not any(n for k,n in ledger["procurement"].items() if k != "spent_mu")
    assert all(s["peak"] <= s["max_active"] and not s["occupied"] for s in ledger["dispatch"]["slots"].values())
    assert ledger["dispatch"]["open_cases"] == v["open_cases"]
    assert not counters["restarted"] and not counters["counters_reset"]
    if capture:
        errors = worker_errors(root,scenario["start"],v["seconds"])
        (data / "worker_errors.json").write_text(json.dumps(errors)+"\n")
    errors = read(data / "worker_errors.json")
    signatures, switches, delays, completed = [], {}, [], []
    by_site = Counter()
    spend = Counter()
    for index, o in enumerate(orders):
        assert index == o["i"] and o["wave"] == index // 48 + 1
        assert 30 <= o["wall_s"] <= 600 and o["tenant"] == f"T{index%8+1:02d}"
        signatures.append([o[k] for k in ("i","model","tenant","wave","duration","injected","wall_s","charged_mu")])
        paid = o["status"] == "succeeded"
        assert paid == (o["injected"] not in ("[fail]", "[stc-reject][pok-reject]"))
        assert o["charged_mu"] == (o["duration"]*500000 if paid else 0)
        attempts = o["attempts"]
        a, b = attempts[0], attempts[-1]
        for seq, x in enumerate(attempts,1):
            site, model, fixed, rate = CONTRACTS[x["upstream"]]
            assert x["seq"] == seq and x["site"] == SITES[site] and x["model"] == o["model"] == model
            assert x["seconds"] == o["duration"] and x["tenant"] == o["tenant"]
            assert x["quote_mu"] == fixed + rate * o["duration"]
            assert x["charged_mu"] == o["charged_mu"]
            assert x["paid_mu"] == (x["quote_mu"] if x["state"]=="succeeded" else 0)
        assert abs(o["wait_s"] - (a["sent"]-a["created"])) < .00001
        assert abs(o["delivery_s"] - (b["closed"]-a["created"])) < .00001
        assert len(attempts) in (1,2) and b["seq"] == len(attempts)
        assert o["purchase_mu"] == sum(x["paid_mu"] for x in attempts) == (b["quote_mu"] if paid else 0)
        if b["state"] != "rejected":
            assert b["finished"] - b["sent"] >= o["wall_s"] - .002
            assert b["polls"] >= 1
        if len(attempts) == 2:
            assert a["site"] != b["site"] and a["state"] == "rejected" and a["retryable"] and not a["paid_mu"]
            assert b["sent"] >= a["finished"] and not b["retryable"]
            if paid:
                switches[index] = (a["site"],b["sent"]-a["finished"])
        if paid:
            assert b["state"]=="succeeded" and o["winner"]==b["site"]
            by_site[b["site"]] += 1
            spend[b["site"]] += b["paid_mu"]
            completed.append(b["closed"])
            delays.append(b["finished"] - b["sent"] - o["wall_s"])
    assert sum(t < 330 for t in completed) == v["delivered_in_window"]
    assert round(60*v["delivered_in_window"]/330,3) == v["window_per_minute"]
    assert v["polls"] == sum(x["polls"] for o in orders for x in o["attempts"])
    assert len(completed) == v["delivered"] and len(switches)==v["switch_delay_s"]["n"]
    assert sum(x["charged_mu"] for x in orders) == v["charged_mu"]
    assert sum(spend.values()) == v["purchase_mu"] == ledger["procurement"]["spent_mu"]
    assert v["authorized_mu"] == v["charged_mu"]+v["released_mu"] == sum(x["duration"]*500000 for x in orders)
    assert v["charged_mu"] == 80000000000 - ledger["customer"]["available_mu"]
    assert min(x["wall_s"] for x in orders)==30
    assert {x["winner"] for x in orders if x["wall_s"]==600} == set(SITES)
    end = max(x["attempts"][-1]["closed"] for x in orders)
    assert abs(end-v["seconds"]) < .001 and round(60*len(completed)/end,3)==v["delivered_per_minute"]
    wave_rows = []
    for wave in (1,2,3):
        cohort = [o for o in orders if o["wave"]==wave]
        done = [o for o in cohort if o["status"]=="succeeded"]
        wave_rows.append(dict(wave=wave, delivered=len(done),
            buy=sum(o["purchase_mu"] for o in done),
            charged=sum(o["charged_mu"] for o in done),
            latency=stats(o["delivery_s"] for o in done),
            switch=stats(switches[o["i"]][1] for o in done if o["i"] in switches)))
    info = {k:v[k] for k in ("seconds","orders","delivered","failed","delivered_per_minute",
        "window_per_minute","delivered_in_window","authorized_mu","charged_mu","released_mu",
        "purchase_mu","duplicate_captures","duplicate_acceptances","customer_held_mu","supplier_held_mu",
        "drift_mu","limited","min_retry_s","polls","polls_per_accepted","open_cases","deadlocks","pending")}
    # Closed orders leave the queue before any admissions at the same instant.
    active = peak = 0
    for _, delta in sorted([(o["attempts"][0]["created"],1) for o in orders] +
                           [(o["attempts"][-1]["closed"],-1) for o in orders]):
        active += delta
        peak=max(peak,active)
    assert active == 0
    best_minute=max(sum(t-60 < x <= t for x in completed) for t in completed)
    info.update(site=by_site, spend=spend, workers=v["workers"], spare=v["candidates"].get("reserve_used",0),
        errors=errors, timeouts=sum(errors.values()), retry503=h["counts"].get("submit:503",0),
        checks=v["readback_pairs"], post=stats(delays), start=scenario["start"],
        peak_outstanding=peak, peak_deliveries=best_minute,
        queue_peak_sampled=max(r["states"].get("queued",0) for r in series),
        processing_peak_sampled=max(r["states"].get("processing",0) for r in series),
        into_drain=stats(t-330 for t in completed if t>=330),
        progress=stats(completed),
        latency=stats(o["delivery_s"] for o in orders if o["status"]=="succeeded"),
        waiting=stats(o["wait_s"] for o in orders if o["status"]=="succeeded"),
        waves=wave_rows, curve=sorted(round(t,2) for t in completed))
    last=max((o for o in orders if o["status"]=="succeeded"),key=lambda o:o["attempts"][-1]["closed"])
    info["last_delivery"]={k:last[k] for k in ("i","wave","wall_s","model","wait_s","accepted_wait_s","delivery_s","winner")}
    return signatures, info, switches


def switch_stats(samples):
    result={}
    for origin in ("all", *SITES):
        groups = {key:{index:v for index,(s,v) in d.items() if origin in ("all",s)}
                  for key,d in samples.items()}
        match = {i for i in groups["before"].keys() & groups["after"].keys()
                 if samples["before"][i][0] == samples["after"][i][0]}
        result[origin] = {
            "all":{k:stats(d.values()) for k,d in groups.items()},
            "paired":{k:stats(d[i] for i in match) for k,d in groups.items()},
            "faster":sum(groups["after"][i]<groups["before"][i] for i in match)}
    return result


def replay(run, filename, seeds):
    data=read(run/"real"/filename)
    assert data["mode"]=="virtual_time_policy_replay" and data["tenants"]==8
    assert [r["seed"] for r in data["rounds"]]==seeds
    results={}
    for policy in POLICIES:
        group=[z for r in data["rounds"] for z in r["strategies"] if z["policy"]==policy]
        assert len(group)==len(seeds)
        results[policy]={}
        for version in LABS:
            values=[p[version] for p in group]
            for v in values:
                assert v["reconciled"] and v["delivered"]+v["failed"]==720
                assert all(x<=cap for x,cap in zip(v["poll_peak_account_min_key_min_key_sec"],[120,60,10]))
            n=sum(v["switch"]["n"] for v in values)
            row={k:sum(v[k] for v in values) for k in ("delivered","failed","expired","purchase_mu","charged_mu","released_mu")}
            row.update(throughput=round(60000*row["delivered"]/sum(v["elapsed_ms"] for v in values),4),
                 switch=round(sum(v["switch"]["n"]*v["switch"]["mean_s"] for v in values)/n,4), n=n)
            results[policy][version]=row
    return results


def aggregate(run,capture,pilot=False):
    labs=PILOT if pilot else LABS
    sig=None
    policies={}
    pooled={k:{} for k in LABS}
    for pos, policy in enumerate(POLICIES,1):
        section, samples = {}, {}
        for version, prefix in labs.items():
            fixture, section[version], samples[version] = read_lab(run/(prefix+str(pos)),policy,version,capture)
            if sig is None:
                sig=fixture
            assert sig==fixture, "different order sequence or sale"
            pooled[version].update({(policy,i):q for i,q in samples[version].items()})
        section["switches"]=switch_stats(samples)
        policies[policy]=section
    totals={}
    for version in LABS:
        totals[version]={k:sum(v[version][k] for v in policies.values()) for k in
            ("orders","delivered","failed","purchase_mu","charged_mu","authorized_mu","released_mu","timeouts",
             "duplicate_acceptances","duplicate_captures","deadlocks","pending","drift_mu","supplier_held_mu","customer_held_mu",
             "limited","retry503","spare","checks")}
        totals[version]["reviews"]=sum(v[version]["open_cases"].get("poll_refunded",0) for v in policies.values())
    directory = "pilot/" if pilot else ""
    return dict(totals=totals, policies=policies, switches=switch_stats(pooled),
        wall=stats(row[6] for row in sig), testing=replay(run,directory+"heldout.json",[11,12,13] if pilot else [21,22,23]),
        tuning=replay(run,directory+"replay.json",[1,2,3]))


def main():
    parser=argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--metrics",type=Path,default=ROOT/".run")
    parser.add_argument("--out",type=Path,default=ROOT/"docs")
    parser.add_argument("--capture",action="store_true",help="count local worker log lines once before archiving")
    args=parser.parse_args()
    if not __debug__:
        raise RuntimeError("Python assertions required")
    result=aggregate(args.metrics,args.capture)
    result["pilot"]=aggregate(args.metrics,args.capture,True)
    for policy in POLICIES:
        assert result["policies"][policy]["before"] == result["pilot"]["policies"][policy]["before"]
    args.out.mkdir(exist_ok=True,parents=True)
    raw=json.dumps(result,ensure_ascii=False,allow_nan=False,indent=2)
    (args.out/"real-summary.json").write_text(raw+"\n")
    page=Path(__file__).with_name("real_view.html").read_text()
    (args.out/"real.html").write_text(page.replace("{{DATA}}",raw.replace("<","\\u003c")))
    print("PASS",result["totals"])


if __name__ == "__main__":
    main()
