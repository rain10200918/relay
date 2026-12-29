"""Compare the two fully verified Relay fixtures. No database, network or credentials needed.

Run after unified_compare.py and unified_compare.py --guard. Reject incompatible
workloads, aggregate in integer micro-yuan, and never publish raw order identities.
"""
from collections import Counter
from datetime import datetime
import json
from math import ceil, isclose
from pathlib import Path


ROOT = Path(__file__).resolve().parents[1]
POLICIES = {"cost": 1, "speed": 2, "balanced": 3}
STAR, POK = "STC-01", "POK-02"
OUTAGE = {"[stc-reject]": STAR, "[pok-reject]": POK}
DIRECTIONS = ("both", STAR, POK)
FAILED = ("[fail]", "[stc-reject][pok-reject]")
SUM_FIELDS = ("http_posts", "orders", "delivered", "failed", "charged_mu", "released_mu",
              "purchase_mu", "gross_margin_mu", "duplicate_captures", "duplicate_acceptances",
              "deadlocks", "pending", "drift_mu")


def load(path):
    return json.loads(path.read_text(encoding="utf-8"))


def describe(values):
    a = sorted(values)
    n = len(a)
    if not n:
        return {"n": 0}
    stats = {"mean": sum(a) / n, "p50": a[ceil(n * .50) - 1],
             "p95": a[ceil(n * .95) - 1], "max": a[-1]}
    return dict(n=n, **{k: round(v, 3) for k, v in stats.items()})


def read_run(base, policy, summary):
    # Rebuild switch times from the terminal refusal and second send. Do not
    # derive them from total task duration or time-to-acceptance.
    s = summary["strategies"][policy]
    orders = sorted(load(base / "orders.json"), key=lambda o: o["i"])
    verified = load(base / "verified.json")
    ledger = load(base / "ledger.json")["global"]
    scenario = load(base / "scenario.json")
    assert s["strategy"] == policy == scenario["strategy"]
    assert s["start"] == scenario["start"] and scenario["profile"] == s["profile"]
    assert all(s[k] == verified[k] for k in (*SUM_FIELDS[1:], "switch_delay_s", "limited",
               "wait_s", "delivery_s", "seconds", "switched", "open_cases"))
    assert [scenario[k] for k in ("unique", "tenants", "duration", "initial", "every_s",
            "per_wave", "repetitions")] == [128, 8, 72, 32, 6, 8, 2]
    assert len(orders) == s["orders"] == ledger["orders"] == 128
    assert s["http_posts"] == 256 and s["limited"] == 4 and s["min_retry_s"] >= 2
    assert s["wrong_tenant_rejected"] == s["conflicting_replays_rejected"] == 8
    assert not any(s[k] for k in ("duplicate_captures", "duplicate_acceptances", "pending",
                                  "drift_mu", "customer_held_mu", "supplier_held_mu", "deadlocks"))
    assert not any(v for k, v in ledger["customer"].items() if k != "available_mu")
    assert not any(v for k, v in ledger["procurement"].items() if k != "spent_mu")
    assert all(not b["occupied"] and b["peak"] <= b["max_active"]
               for b in ledger["dispatch"]["slots"].values())
    assert not ledger["dispatch"]["quota_drift"] and not ledger["dispatch"]["pending_orders"]
    assert ledger["dispatch"]["open_cases"] == s["open_cases"]
    assert not (set(s["open_cases"]) - {"poll_refunded"})

    reserve, reserve_success = Counter(), 0
    signature = []
    actual, attempts, finished, switch, all_delays = Counter(), Counter(), [], {}, []
    for i, o in enumerate(orders):
        trace, tag = o["attempts"], o["injected"]
        assert o["i"] == i and o["duration"] in (15, 16, 20, 25, 30)
        assert tag in (*OUTAGE, *FAILED, "[429]", "")
        assert o["model"] in ("seedance-2.6", "seedance-2.5", "happywan")
        assert o["tenant"] == f"T{i % 8 + 1:02d}"
        assert o["status"] == ("failed" if tag in FAILED else "succeeded")
        ok = o["status"] == "succeeded"
        assert o["charged_mu"] == (o["duration"] * 500_000 if ok else 0)
        signature.append((i, o["tenant"], o["model"], o["duration"], tag, o["charged_mu"]))
        first, last = trace[0], trace[-1]
        assert last["state"] == ("rejected" if tag == FAILED[1] else o["status"])
        assert o["purchase_mu"] == sum(a["paid_mu"] for a in trace)
        assert o["purchase_mu"] == (last["quote_mu"] if ok else 0)
        for a in trace:
            assert a["site"] in (STAR, POK) and a["created"] <= a["sent"] <= a["finished"] <= a["closed"]
            attempts[a["site"]] += 1
        if ok:
            finished.append(last["closed"])
            actual[last["site"]] += 1
        expected_retry = tag == FAILED[1] or OUTAGE.get(tag) == first["site"]
        assert len(trace) == (2 if expected_retry else 1)
        assert not first.get("reserve_used")
        if expected_retry:
            if last.get("reserve_used"):
                reserve[last["site"]] += 1
                reserve_success += int(ok)
            assert first["state"] == "rejected" and first["retryable"] and first["paid_mu"] == 0
            assert first["site"] != last["site"] and last["sent"] >= first["finished"]
            delay = last["sent"] - first["finished"]
            all_delays.append(delay)
            if ok:
                assert first["site"] == OUTAGE[tag]
                switch[i] = delay

    delivered = len(finished)
    assert s["candidates"].get("reserve_used", 0) == sum(reserve.values())
    if "failover_stats" in s:
        assert s["failover_stats"]["reserve_success"] == reserve_success
        assert Counter(s["failover_stats"]["reserve_by_site"]) == reserve
    assert actual == Counter(s["delivered_by_site"]) and attempts == Counter(s["sent"])
    assert delivered == s["delivered"] == 122 and s["failed"] == 6
    elapsed = max(o["attempts"][-1]["closed"] for o in orders)
    assert isclose(elapsed, s["seconds"], abs_tol=.00051)
    assert round(60 * delivered / elapsed, 3) == s["delivered_per_minute"]
    assert sum(n < 72 for n in finished) == s["delivered_in_window"]
    assert sum(o["charged_mu"] for o in orders) == s["charged_mu"]
    assert sum(o["purchase_mu"] for o in orders) == s["purchase_mu"] == ledger["procurement"]["spent_mu"]
    assert s["authorized_mu"] == s["released_mu"] + s["charged_mu"] == sum(o["duration"] * 500_000 for o in orders)
    assert s["gross_margin_mu"] == s["charged_mu"] - s["purchase_mu"]
    assert s["switch_delay_s"]["n"] == len(switch)
    assert all(s["switch_delay_s"][k] == v for k, v in describe(switch.values()).items())
    assert sum(s["switched"].values()) == len(switch)
    assert sum(s["workers"].values()) == sum(attempts.values())

    data = {k: s[k] for k in (*SUM_FIELDS, "seconds", "authorized_mu", "customer_held_mu",
            "supplier_held_mu", "limited", "min_retry_s", "delivered_per_minute",
            "window_per_minute", "delivered_in_window", "max_delivered_60s", "peak_outstanding",
            "polls_per_accepted", "wrong_tenant_rejected", "conflicting_replays_rejected")}
    for k in ("delivery_s", "wait_s", "transfer_s", "accepted_wait_s"):
        data[k] = describe(o[k] for o in orders if o["status"] == "succeeded")
        assert all(s[k][m] == v for m, v in data[k].items())
    redis = s["worker_redis_timeout_lines"]
    data.update(start=datetime.fromisoformat(s["start"]).isoformat(timespec="seconds"),
                delivered_by_site=dict(actual), redis_timeouts=sum(redis.values()),
                redis_dispatch=redis.get("dispatch", 0), redis_poll=redis.get("poll", 0),
                attempts=sum(attempts.values()), two_sites=s["candidates"].get("two_providers", 0),
                reserve_used=sum(reserve.values()), reserve_success=reserve_success,
                reserve_star=reserve[STAR], reserve_pokoo=reserve[POK],
                refund_reviews=s["open_cases"].get("poll_refunded", 0),
                all_second_attempts_s=describe(all_delays),
                star_peak=s["busy_slots"]["stc-scope"], pokoo_peak=s["busy_slots"]["pok-02-scope"])
    return signature, data, switch, finished


def switches(samples, seq):
    """Match by policy and input position. The specified failed site fixes direction."""
    old, new = samples
    keys = old.keys() | new.keys()
    common = old.keys() & new.keys()

    def group(indices):
        ids = sorted(indices)
        return dict(n=len(ids), before=describe(old[i] for i in ids if i in old),
                    after=describe(new[i] for i in ids if i in new))

    return dict(eligible_injections=seq, all=group(keys), matched=group(common),
                before_only=len(old.keys()-common), after_only=len(new.keys()-common),
                neither=seq-len(keys),
                faster_matched=sum(new[i] < old[i] for i in common),
                matched_delta_s=describe(new[i]-old[i] for i in common))


def compare(run):
    versions = (("unified", "mf"), ("guard", "mg"))
    reference = None
    results, charts = {}, {}
    pooled = [dict(), dict()]
    for step, (name, folder) in enumerate(versions):
        summary = load(run / (name + "-summary.json"))
        exp = summary["experiment"]
        assert exp["mode"] == "local_simulators" and exp["same_workload"]
        assert [exp[k] for k in ("tenants", "policies", "replicas_per_service", "submit_window_s",
                "first_wave_orders", "follow_up_orders", "every_s", "paired_http_posts",
                "sales_unit_mu_per_s")] == [8, 3, 2, 72, 32, 8, 6, True, 500_000]
        assert exp["station_keys"] == {STAR: 2, POK: 1}
        key = ("before", "after")[step]
        for policy, suffix in POLICIES.items():
            base = run / f"{folder}{suffix}" / "metrics"
            sig, result, changed, finished = read_run(base, policy, summary)
            assert Counter(o[2] for o in sig) == exp["models"]
            assert Counter(o[4] or "normal" for o in sig) == exp["injections"]
            if reference is None:
                reference = sig
            assert sig == reference, f"{key} {policy} has a different order schedule"
            results.setdefault(policy, {})[key] = result
            pooled[step].update({(policy, i): v for i, v in changed.items()})
            charts.setdefault(policy, {})[key] = sorted(round(t, 3) for t in finished)
        for field in SUM_FIELDS:
            assert sum(r[key][field] for r in results.values()) == summary["totals"][field]
        assert sum(summary["totals"]["switched"].values()) == len(pooled[step])

    def filter_keys(policy, origin):
        return {(k, i) for k in POLICIES for i, _, _, _, tag, _ in reference
                if policy in ("all", k) and tag in OUTAGE and origin in ("both", OUTAGE[tag])}

    totals = {}
    for k in ("before", "after"):
        totals[k] = {f: sum(r[k][f] for r in results.values()) for f in
                     (*SUM_FIELDS, "authorized_mu", "customer_held_mu", "supplier_held_mu",
                      "refund_reviews", "redis_timeouts", "limited", "redis_dispatch", "redis_poll",
                      "two_sites", "attempts", "reserve_used", "reserve_success", "reserve_star", "reserve_pokoo", "wrong_tenant_rejected", "conflicting_replays_rejected")}
    results["all"] = totals
    for policy, sections in results.items():
        sections["switches"] = {}
        for origin in DIRECTIONS:
            ids = filter_keys(policy, origin)
            selected = [{j: rows[j] for j in ids if j in rows} for rows in pooled]
            sections["switches"][origin] = switches(selected, len(ids))
    report = dict(per_policy_orders=128, tenants=8, submit_s=72, sales_mu_per_second=500_000,
                  methods=dict(switch="first refusal finished_at to second sent_at, delivered orders",
                               matched="same test index and policy, same origin and scenario, switched in both runs",
                               latency="created_at through terminal_at on delivered orders",
                               throughput="delivered per minute through final terminal order",
                               redis="worker Redis socket I/O timeout log lines during the run"),
                  totals=results.pop("all"), policies=results)
    return report, charts


def solo_comparison(run):
    """Only compare complete pairs. Single-station throughput includes drain."""
    files = {(k, version): run / f"m{prefix}{suffix}" / "metrics" / "solo.json"
             for k, suffix in POLICIES.items()
             for version, prefix in (("before", "j"), ("after", "i"))}
    if not any(p.exists() for p in files.values()):
        return {}
    data = {site: {k: {} for k in POLICIES} for site in (STAR, POK)}
    for (k, version), path in files.items():
        record = load(path)
        assert record["strategy"] == k
        assert record["profile"] == ("prev_" if version == "before" else "solo_") + k
        assert [record[f] for f in ("tenants","submission_window_s","initial","per_wave","every_s")] == [8,50,16,8,10]
        assert not record["drift_mu"] and not record["deadlocks"]
        assert record["open_cases"] == {"poll_refunded": 2}
        for site, group in data.items():
            s = record["sites"][site]
            assert s["delivered"] == 54 and s["failed"] == 2 and s["orders"] == 56 and s["http_posts"] == 112 + s.get("replayed_503",0)
            assert s["charged_mu"] == 607_500_000 and s["released_mu"] == 22_500_000
            assert s["authorized_mu"] == s["released_mu"] + s["charged_mu"]
            assert s["purchase_mu"] > 0 and s["download_checks"] == 8
            assert s["limited"] == 2 and s["min_retry_s"] >= 2
            assert not any(s[f] for f in ("drift_mu", "cross_provider", "duplicate_captures"))
            assert abs(s["seconds"]*s["delivered_per_minute"]/60 - s["delivered"]) < .01
            assert sum(s["workers"].values()) == sum(s["keys"].values()) == 56
            counters = s["redis_delta"]
            assert not counters["restarted"] and not counters["counters_reset"]
            group[k][version] = {f: s[f] for f in ("orders","delivered","failed","seconds","delivered_per_minute",
                "purchase_mu","charged_mu","released_mu","wait_s","delivery_s","polls","redis_delta")}
            group[k][version]["redis_timeouts"] = sum(s["worker_redis_timeout_lines"].values())
            group[k][version]["replayed_503"] = s.get("replayed_503", 0)
    return data


def build(run, out):
    if not __debug__:
        raise RuntimeError("Enable Python assertions for the workload checks")
    report, charts = compare(run)
    report["solo"] = solo_comparison(run)
    payload = json.dumps([report, charts], ensure_ascii=False, allow_nan=False,
                         separators=(",", ":")).replace("<", "\\u003c")
    out.mkdir(exist_ok=True, parents=True)
    (out / "guard-summary.json").write_text(json.dumps(report, ensure_ascii=False, indent=2,
                                                      allow_nan=False) + "\n", encoding="utf-8")
    (out / "guard.html").write_text(PAGE.replace("{{REPORT}}", payload), encoding="utf-8")



PAGE = r"""<!doctype html>
<html lang="zh-CN"><head><meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1">
<meta http-equiv="Content-Security-Policy" content="default-src 'none'; style-src 'unsafe-inline'; script-src 'unsafe-inline'; base-uri 'none'">
<title>映流 Relay · 双渠道调度前后对照</title>
<style>
:root{color-scheme:dark;--page:#0d1119;--card:#151c28;--line:#293548;--fg:#edf4fe;--sub:#acbcd2;--old:#aeaaed;--new:#51d2bc;--warn:#ffc485}
*{box-sizing:border-box}body{margin:0;background:var(--page);color:var(--fg);font:15px/1.6 "PingFang SC","Microsoft Yahei",system-ui,sans-serif;font-variant-numeric:tabular-nums}
main{max-width:1240px;padding:28px 28px 60px;margin:auto}header,.split,.tabs,.legend{display:flex;justify-content:space-between;align-items:center;flex-wrap:wrap;gap:12px}
header{font-size:14px;color:var(--sub);border-bottom:1px solid var(--line);padding-bottom:20px;margin-bottom:26px}
.brand{display:flex;align-items:center;color:var(--fg);font-weight:650;gap:10px;font-size:16px}
.mark{display:inline-block;width:24px;height:20px;transform:skew(-18deg);border-left:6px solid var(--new);border-right:6px solid var(--new);position:relative}
.mark:before{content:"";position:absolute;inset:0 3px;background:var(--new)}
h1,h2{letter-spacing:-.02em;line-height:1.25;margin:0 0 8px}h1{font-size:clamp(29px,3.2vw,40px)}h2{font-size:21px}p{margin:6px 0;color:var(--sub)}
small,footer,.muted,.note{font-size:13px;color:var(--sub)}b{font-weight:620}strong{color:var(--fg)}.fine{font-size:13px}footer{line-height:1.85;padding-top:12px}
.cards{display:grid;grid-template-columns:repeat(4,minmax(0,1fr));gap:14px;margin:24px 0 18px}
.cards>div,section{background:var(--card);border:1px solid var(--line);border-radius:14px;min-width:0}
.cards>div{padding:16px 20px}.cards b{display:block;margin:4px 0;font-size:clamp(21px,2.35vw,30px);line-height:1.4;white-space:nowrap}
section{margin:16px 0;padding:22px 24px}.split{margin-bottom:12px}.split h2{margin:0}.tabs{justify-content:flex-start;gap:4px}
button{border:1px solid transparent;font:inherit;font-size:14px;padding:6px 11px;color:var(--sub);background:transparent;border-radius:7px;cursor:pointer}
button:hover{color:var(--fg);background:#1d2635}button[aria-pressed=true]{background:#263d45;color:#92f1df;border-color:#395864}
button:focus-visible{outline:2px solid var(--new);outline-offset:2px}
.legend{justify-content:flex-start;font-size:13px;color:var(--sub)}.legend span:before{display:inline-block;content:"";width:10px;height:10px;border-radius:3px;background:var(--old);margin-right:6px}.legend span+span:before{background:var(--new)}
.scroll{overflow-x:auto;overscroll-behavior-x:contain}table{width:100%;border-collapse:collapse;white-space:nowrap;text-align:right;font-size:14px}
th{font-weight:500;color:var(--sub);font-size:13px}td,th{padding:11px 10px;border-bottom:1px solid var(--line)}td:first-child,th:first-child{text-align:left;padding-left:0}td:last-child,th:last-child{padding-right:0}tbody tr:hover{background:#1b2434}
.old{color:var(--old)}.new{color:var(--new)}.caution{color:var(--warn)}.arrow{margin:0 6px;color:#71839c}.change{display:block;font-size:12px}
.note{margin:14px 0 0}.topline{border-top:1px solid var(--line);padding-top:18px;margin-top:22px}
.chart{display:grid;grid-template-columns:minmax(0,1.3fr) minmax(0,1fr);align-items:center;gap:28px;margin-top:20px}
#plot{display:block;width:100%}#plot text{fill:var(--sub);font-size:13px}#plot .grid{stroke:var(--line)}.switch{font-size:14px}.switch .split{margin-top:12px;margin-bottom:6px}
.bar{height:7px;background:var(--line);margin:5px 0;border-radius:4px;overflow:hidden}.bar span{height:100%;display:block;background:var(--old);border-radius:4px;min-width:0}.bar+.bar span{background:var(--new)}
.flag{color:var(--new);font-size:13px;font-weight:600}
aside{border-left:3px solid #637694;padding:0 14px;margin:17px 0 2px;color:var(--sub);line-height:1.8;font-size:14px}
@media(max-width:900px){.cards{grid-template-columns:1fr 1fr}.chart{grid-template-columns:1fr;gap:12px}.cards b{font-size:26px}}
@media(max-width:600px){main{padding:18px 12px 36px}section{padding:17px 14px}.cards{gap:9px;margin:16px 0}.cards>div{padding:12px}.cards b{font-size:20px}.cards small{font-size:12px}button{font-size:13px;padding:6px 8px}h2{font-size:18px}td,th{padding:10px 8px}#plot text{font-size:18px}}
@media print{*{color:#131c2c!important;background:white!important}.old{color:#564585!important}.new{color:#006d5c!important}main{padding:0}section,.cards>div{break-inside:avoid;padding:10px}.scroll{overflow:visible}td,th{padding:4px;font-size:10px}.tabs button[aria-pressed=false]{display:none}.bar{display:none}.change{font-size:10px}#plot text{fill:#212132}}
</style></head>
<body><main>
<header><div class="brand"><i class="mark"></i>映流 Relay　<span class="muted">/　调度实验</span></div><span id="stamp"></span></header>
<h1>双渠道调度优化前后对照</h1>
<p>星创双 Key × Pokoo 单 Key　·　8 租户　·　四服务各双副本　·　每轮三种策略同机并行</p>
<div id="cards" class="cards"></div>
<section>
<div class="split"><h2>交付与采购</h2><div class="legend"><span>优化前</span><span>优化后</span></div></div>
<div class="scroll"><table id="perf"></table></div>
<p class="note">每组 128 笔，首波 64 次并发请求，随后每 6 秒追加 8 笔双发订单，持续 72 秒。全程吞吐从开始注入算到最后一笔订单终态，含清空队列。只计转存成功的交付。</p>
<div class="topline split"><h2>累计交付</h2><div class="tabs" id="policy" aria-label="交付策略"></div></div>
<div class="chart"><div><svg id="plot" viewBox="0 0 560 218" role="img" aria-label="两轮累计交付与停止注入时间"></svg></div>
<div class="scroll"><table id="detail"></table></div></div>
<p class="note" id="detail-note"></p>
</section>
<section>
<div class="split"><h2>跨渠道切换等待</h2><div class="tabs" id="direction" aria-label="切换方向"></div></div>
<p class="fine">计时从首站明确拒绝到备用站实际发出第二次请求，仅统计最终交付的改派。双站均拒绝的订单单列核账。</p>
<div class="split topline"><div class="tabs" id="cohort" aria-label="样本选择"></div><div class="legend"><span>优化前</span><span>优化后</span></div></div>
<div class="scroll"><table id="failover"></table></div>
<div class="chart"><div class="switch" id="bars"></div><div><aside id="mix"></aside><p class="note">同单对比按策略、序号、租户、模型、时长和注入条件匹配，要求两轮都触发同方向改派。P95 使用最近秩法，样本少于 20 笔时与最大值相同。无样本显示为横线。</p></div></div>
</section>
<section>
<div class="split"><h2>备用容量与 Redis</h2><span class="flag">按 Worker 日志与派发记录复核</span></div>
<div class="scroll"><table id="capacity"></table></div>
<p class="note" id="capacity-note"></p>
</section>
<section>
<div class="split"><h2>逐单核账</h2><div class="tabs" id="bill-policy" aria-label="核账策略"></div></div>
<div class="scroll"><table id="accounting"></table></div>
<aside id="bill-note"></aside>
</section>
<section id="single" hidden>
<div class="split"><h2>分站运行</h2><div class="tabs" id="site" aria-label="单独开启的模拟站"></div></div>
<div class="scroll"><table id="solo"></table></div>
<p class="note">独立库分两阶段，先只开星创，清空订单后再只开 Pokoo。每站每策略各 56 单，首批 16 单，每隔 10 秒追加 8 单，持续 50 秒，所有订单都并发提交两次。每组交付 54 单，2 单预设失败，实扣 ¥607.50，释放 ¥22.50，差异 ¥0。单站没有备用站，三种策略只能从站内可用合同和 Key 中选路。</p>
<p class="note">两版各重新编译运行一轮。吞吐含排空，排队统计全部 56 单，交付延时统计 54 笔成功订单。Redis 调用按本次专用实例的 EVAL 与 EVALSHA 调用数合计，含后台检查。多条脚本可共用一次往返。</p>
</section>
<footer id="method"></footer>
</main>
<script>
(()=>{
"use strict"
const [report, curves]={{REPORT}}, totals=report.totals, runs=report.policies
const names={cost:'成本优先',speed:'速度优先',balanced:'均衡'}, allNames={...names,all:'三组合计'}
const keys=Object.keys(names), $=id=>document.getElementById(id), views={...runs,all:totals}
const sm=x=>x==null?'—':x.toLocaleString('en-US'), n=(x,k=2)=>x==null?'—':x.toFixed(k), money=(x,p=2)=>'¥'+(x/1e6).toLocaleString('en-US',{minimumFractionDigits:p,maximumFractionDigits:p})
const pair=(a,b,fmt=n)=>'<span class="old">'+fmt(a)+'</span><span class="arrow">→</span><span class="new">'+fmt(b)+'</span>'
const delta=(a,b,up=false)=>{
  if(!a||b==null)return ''
  const change=(b-a)/a*100
  return '<span class="change '+(Math.abs(change)<.005?'muted':(change>0)===up?'new':'caution')+'">'+(change>0?'+':'')+n(change)+'%</span>'
}
const metric=(a,b,up=false,fmt=n)=>pair(a,b,fmt)+delta(a,b,up)
const numberPair=(a,b)=>pair(a,b,sm)
function tbl(id,head,rows){
  const row=(cells,cell)=>'<tr>'+cells.map(c=>'<'+cell+'>'+c+'</'+cell+'>').join('')+'</tr>'
  $(id).innerHTML='<thead>'+row(head,'th')+'</thead><tbody>'+rows.map(c=>row(c,'td')).join('')+'</tbody>'
}
function tabs(id,labels,action){
  const parent=$(id)
  const select=val=>{
    for(const b of parent.children)b.setAttribute('aria-pressed',String(b.value===val))
    action(val)
  }
  for(const [value,label] of Object.entries(labels)){
    const b=document.createElement('button')
    b.value=value;b.textContent=label;b.onclick=()=>select(value);parent.appendChild(b)
  }
  select(Object.keys(labels)[0])
}
const top=totals.switches.both.all
const a=totals.before,b=totals.after
if(report.solo['STC-01']){
 $('single').hidden=false
 tabs('site',{'STC-01':'仅星创','POK-02':'仅 Pokoo'},site=>{
  const calls=r=>r.redis_delta.eval+r.redis_delta.evalsha
  tbl('solo',['策略','全程交付 / 分','平均排队 · 秒','P95 交付 · 秒','采购总额','503 重试','Redis 超时行','Lua 调用次数'],keys.map(k=>{
   const {before:x,after:y}=report.solo[site][k]
   return [names[k],metric(x.delivered_per_minute,y.delivered_per_minute,true),metric(x.wait_s.mean,y.wait_s.mean),
     metric(x.delivery_s.p95,y.delivery_s.p95),pair(x.purchase_mu,y.purchase_mu,v=>money(v,4)),
     numberPair(x.replayed_503,y.replayed_503),numberPair(x.redis_timeouts,y.redis_timeouts),numberPair(calls(x),calls(y))]
  }))
 })
}
const stamp=value=>value.slice(0,16).replace('T',' ')
$('stamp').textContent=stamp(runs.cost.before.start)+'　→　'+stamp(runs.cost.after.start)+'　·　本地模拟'
$('cards').innerHTML=[
 ['交付完成',numberPair(a.delivered,b.delivered),'每轮 '+a.orders+' 笔去重订单'],
 ['平均切换等待 · 秒',pair(top.before.mean,top.after.mean),'成功改派 '+numberPair(top.before.n,top.after.n)+' 笔'],
 ['Redis 超时 · 行',numberPair(a.redis_timeouts,b.redis_timeouts),'派发与查单的超时日志'],
 ['账本差异',pair(a.drift_mu,b.drift_mu,money),'每轮客户实扣 '+money(a.charged_mu)]
].map(([label,value,foot])=>'<div>'+label+'<b>'+value+'</b><small>'+foot+'</small></div>').join('')
tbl('perf',['策略','全程交付 / 分','初次排队均值 · 秒','平均交付 · 秒','P95 交付 · 秒','采购总额','单条采购'],keys.map(k=>{
 const {before:x,after:y}=runs[k]
 return [names[k],metric(x.delivered_per_minute,y.delivered_per_minute,true),metric(x.wait_s.mean,y.wait_s.mean),
  metric(x.delivery_s.mean,y.delivery_s.mean),metric(x.delivery_s.p95,y.delivery_s.p95),
  metric(x.purchase_mu,y.purchase_mu,false,money),pair(x.purchase_mu/x.delivered,y.purchase_mu/y.delivered,v=>money(v,3))]
}))
function plot(k){
 const {before:x,after:y}=runs[k], c=curves[k]
 const width=Math.ceil(Math.max(x.seconds,y.seconds)/20)*20
 const X=t=>42+t/width*490,Y=count=>188-count/128*154
 let g=''
 for(let i=0;i<=128;i+=32)g+='<path d="M42 '+Y(i)+'h490" class="grid"/><text x="33" y="'+(Y(i)+5)+'" text-anchor="end">'+i+'</text>'
 const stride=20*Math.ceil(width/140)
 for(let i=0;i<=width;i+=stride)g+='<text x="'+X(i)+'" y="211" text-anchor="middle">'+i+'s</text>'
 g+='<path d="M'+X(72)+' 25v163" stroke="#9aacc9" stroke-dasharray="4 4"/><text x="'+X(72)+'" y="17" text-anchor="middle">停止注入 · 72s</text>'
 for(const key of ['before','after']){
  const line='M42 188'+c[key].map((t,i)=>'H'+X(t)+'V'+Y(i+1)).join('')
  g+='<path d="'+line+'" stroke="var(--'+(key==='before'?'old':'new')+')" stroke-width="2.1" fill="none"/>'
 }
 $('plot').innerHTML=g
 const values=[['首 72 秒交付 / 分',x.window_per_minute,y.window_per_minute],
  ['清空队列用时 · 秒',x.seconds-72,y.seconds-72],['转存阶段均值 · 秒',x.transfer_s.mean,y.transfer_s.mean],
  ['每笔受理查单次数',x.polls_per_accepted,y.polls_per_accepted],
  ['星创 / Pokoo 交付',...[x,y].map(r=>[r.delivered_by_site['STC-01']||0,r.delivered_by_site['POK-02']||0].join(' / '))]]
 tbl('detail',['指标','优化前','优化后'],values.map(([label,l,r])=>[label,...[l,r].map(val=>typeof val==='number'?n(val):val)]))
 $('detail-note').textContent=names[k]+'全程耗时 '+n(x.seconds)+' → '+n(y.seconds)+' 秒。排队从建单算到首次派单，交付从建单算到最终交付，均只统计成功订单。'
}
tabs('policy',names,plot)
let dir='both',group='all'
function switching(){
 const rows=Object.keys(allNames).map(k=>views[k].switches[dir][group])
 tbl('failover',['策略','成功样本','平均 · 秒','变化','P50 · 秒','P95 · 秒','最长 · 秒'],rows.map(({before:l,after:r},i)=>[
  Object.values(allNames)[i],numberPair(l.n,r.n),pair(l.mean,r.mean),delta(l.mean,r.mean)||'—',pair(l.p50,r.p50),pair(l.p95,r.p95),pair(l.max,r.max)]))
 const cap=Math.max(.001,...rows.flatMap(z=>[z.before.mean||0,z.after.mean||0]))
 const bar=v=>'<div class="bar"><span style="width:'+((v||0)*100/cap)+'%"></span></div>'
 $('bars').innerHTML='<b>平均改派等待 · 秒</b>'+rows.slice(0,3).map(({before:l,after:r},i)=>'<div class="split"><span>'+Object.values(names)[i]+'</span><span>'+pair(l.mean,r.mean)+'</span></div>'+bar(l.mean)+bar(r.mean)).join('')
 const f=totals.switches[dir]
 $('mix').innerHTML='<strong>两轮各注入 '+f.eligible_injections+' 笔指定单站拒绝。</strong> 其中 '+f.matched.n+' 笔两轮都切换，'+f.before_only+' 笔仅优化前切换，'+f.after_only+' 笔仅优化后切换，'+f.neither+' 笔两轮均直接选到可用站。'+(f.matched.n?'匹配样本中 '+f.faster_matched+' 笔切换更快。':'本方向缺少同时切换的样本。')
}
tabs('direction',{both:'双向合计','STC-01':'星创 → Pokoo','POK-02':'Pokoo → 星创'},key=>{dir=key;switching()})
tabs('cohort',{all:'各轮实际切换',matched:'两轮都切换的同单'},key=>{group=key;switching()})
tbl('capacity',['策略','双站可选 / 派发','星创在途峰值','Pokoo 在途峰值','优化后备用槽使用','派发超时','查单超时','超时合计'],keys.map(k=>{
 const {before:l,after:r}=runs[k]
 return [names[k],pair(l,r,o=>o.two_sites+' / '+o.attempts),numberPair(l.star_peak,r.star_peak),numberPair(l.pokoo_peak,r.pokoo_peak),r.reserve_used+' 次',
  numberPair(l.redis_dispatch,r.redis_dispatch),numberPair(l.redis_poll,r.redis_poll),numberPair(l.redis_timeouts,r.redis_timeouts)]
}))
$('capacity-note').textContent='优化后使用备用槽 '+b.reserve_used+' 次，星创 '+b.reserve_star+' 次、Pokoo '+b.reserve_pokoo+' 次，最终成功交付 '+b.reserve_success+' 笔。超时按每组开始至结束期间 Worker 的 Redis 套接字 I/O 超时日志行数统计，多行可能属于同一次抖动。'
function audit(k){
 const {before:l,after:r}=views[k]
 const cols=[['客户冻结','authorized_mu'],['客户实扣','charged_mu'],['失败释放','released_mu'],['采购净额','purchase_mu'],['客户仍冻结','customer_held_mu'],['采购仍预占','supplier_held_mu'],['账务差异','drift_mu']]
 tbl('accounting',['阶段',...cols.map(([label])=>label)],[l,r].map((v,i)=>[i?'优化后':'优化前',...cols.map(([,field])=>money(v[field],field==='purchase_mu'?4:2))]))
 const vals=[['重复受理','duplicate_acceptances'],['重复扣费','duplicate_captures'],['未结订单','pending'],['数据库死锁','deadlocks'],['退款复核','refund_reviews'],['429 限流','limited']]
 $('bill-note').innerHTML='每轮 '+l.http_posts+' 次有效提交，经幂等去重后 '+l.orders+' 笔订单。'+l.delivered+' 笔交付，'+l.failed+' 笔预设失败均释放冻结。<br>'+vals.map(([label,f])=>label+' '+numberPair(l[f],r[f])).join('　')
}
tabs('bill-policy',{all:'三组合计',...names},audit)
$('method').innerHTML='<strong>如何解读</strong>　每组 43 条 Seedance 2.6、43 条 Seedance 2.5 和 42 条 HappyWan。相同任务序列、相同租户分配和故障条件。每组双站均拒绝 2 笔，受理后生成失败 4 笔。切换样本受首选渠道影响，需结合两轮都切换的同单判断。<br>星创模拟 30 秒生成，Pokoo 常规任务首次查单完成，交付固定 5 秒 MP4 到 Snap 开发 S3。采购按模拟合同折算。每种策略各运行一次，优化前部分时段与构建任务重叠。机器资源争用、缓存和存储波动会影响结果，无法从一轮对照推算生产吞吐上限。'
})()
</script></body></html>"""


if __name__ == "__main__":
    import argparse
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--metrics", type=Path, default=ROOT / ".run", help="directory containing *-summary.json and per-lab data")
    parser.add_argument("--out", type=Path, default=ROOT / "docs", help="destination for offline HTML and JSON")
    args = parser.parse_args()
    build(args.metrics, args.out)

