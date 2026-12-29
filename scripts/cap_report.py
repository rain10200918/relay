"""Compile a standalone Chinese capacity report, from recorded files only.

Python 3.10+, standard library. No database, subprocess, browser or network.
Recognises phase.json, optional active-phase sampling, final/audit snapshots
and the checked serial/clock replay summaries. Does not inspect .env, cache,
station data or other private files. Only reports inside the results directory embed relative links.
"""
import argparse
from bisect import bisect_right
from collections import defaultdict
import csv
import datetime as dt
import gzip
import json
import math
from pathlib import Path
import re
from statistics import mean, pstdev
from urllib.parse import quote

ROOT = Path(__file__).resolve().parents[1]
DEFAULT = ROOT / ".run/cp/results"
TEMPLATE = Path(__file__).with_suffix(".html")
ROLES = ("api", "admin", "worker", "transfer")
OBSERVED = ROLES + ("redis-server", "starcreate", "capramp", "balancer")
COUNTERS = ("orders", "outstanding", "delivered", "unsuccessful", "sent", "deadlocks")
GAUGES = ("db_active", "db_sessions", "locks", "outstanding", "queued", "inflight",
          "transferring", "outbox", "due", "redis_ms", "load", "redis_bytes")
ZERO = ("bad_order", "bad_buy", "duplicate_capture", "duplicate_generation", "accepted_lost",
        "pending", "unresolved", "open_transfers", "occupied", "customer_held_mu",
        "supplier_held_mu", "drift_mu")
OPERATIONS = ("create", "query", "cancel")


def read(path, default=None):
    if not path.is_file():
        return {} if default is None else default
    try:
        return json.loads(path.read_text(encoding="utf8"))
    except (ValueError, OSError) as exc:
        raise ValueError(f"Cannot read {path.name}") from exc


def stream(path):
    if not path.exists():
        return
    op = gzip.open if path.suffix == ".gz" else open
    with op(path, "rt", encoding="utf8") as source:
        for line in source:
            try:
                yield json.loads(line)
            except ValueError:
                # A live snapshot can end in a line the writer hasn't closed.
                if line.endswith("\n"):
                    raise


def existing(folder, stem):
    file = folder / stem
    return file.with_suffix(file.suffix + ".gz") if not file.exists() else file


def nums(items, key):
    return [x[key] for x in items if isinstance(x.get(key), (int, float))]


def peak(items, key):
    return max(nums(items, key), default=None)


def percentile(values, percentage):
    if values:
        return sorted(values)[math.ceil(len(values) * percentage / 100) - 1]


def delta(before, after, key):
    a, b = before.get(key), after.get(key)
    return None if a is None or b is None else b - a


def ratio(a, b):
    if a is not None and b and b > 0:
        return a / b


def subtract(points, key):
    # Counters are process-local. A restart is a distinct process file.
    valid = nums(points, key)
    return sum(max(0, b - a) for a, b in zip(valid, valid[1:])) if len(valid) > 1 else None


def runtime(rows):
    by_role = defaultdict(list)
    for name, samples in rows.items():
        m = re.fullmatch(r"cap_(api|admin|worker|transfer)_[0-9]+", name)
        if m and samples:
            by_role[m[1]].append(samples)
    result = {}
    for role, streams in by_role.items():
        samples = [r for seq in streams for r in seq]

        def total(k):
            diffs = [v for seq in streams if (v := subtract(seq, k)) is not None]
            return sum(diffs) if diffs else None

        result[role] = {
            "streams": len(streams), "samples": len(samples),
            **{k: peak(samples, k) for k in ("heap", "gc_pct", "pool", "max", "active", "goroutines")},
            **{k: total(k) for k in ("acquires", "waits", "cancel", "gc", "pause_ns")},
            "acquire_us": ratio(total("acquire_ns"), (total("acquires") or 0) * 1000),
        }
    return result


def resources(samples):
    # Keep all samples for statistics. The chart only needs a bounded
    # number of points, so preserve each bucket's maximum for each series.
    data = []
    processes, groups = defaultdict(list), defaultdict(list)
    for sample in samples:
        row = {k: sample[k] for k in (*GAUGES, "at") if k in sample}
        service_cpu = service_rss = 0
        found = False
        for role, ps in sample.get("ps", {}).items():
            if role not in OBSERVED:
                continue
            processes[role].append(ps)
            if role in ROLES:
                found = True
                service_cpu += ps["cpu"]
                service_rss += ps["rss_kb"]
        if found:
            row.update(cpu=round(service_cpu, 2), rss_mb=round(service_rss / 1024, 2))
        if "mq" in sample:
            row["ready"] = sample["mq"].get("ready")
        for name in ("pg", "mq"):
            box = sample.get(name + "_container")
            if box:
                groups[name].append({**box, "at": sample["at"]})
        data.append(row)
    summary = {k: peak(data, k) for k in (*GAUGES, "cpu", "rss_mb", "ready")}
    summary.update(
        n=len(data), redis_n=len(nums(data, "redis_ms")), mq_n=len(nums(data, "ready")),
        redis_p95=percentile(nums(data, "redis_ms"), 95),
        redis_p99=percentile(nums(data, "redis_ms"), 99),
        redis_error=sum(bool(s.get("redis_error")) for s in samples),
        db_error=sum(bool(s.get("db_error")) for s in samples),
        mq_error=sum(bool(s.get("mq_probe_unavailable")) for s in samples),
        ps_error=sum(bool(s.get("ps_error")) for s in samples),
        ps={role: {k: peak(values, k) for k in ("cpu", "n", "rss_kb")}
            for role, values in processes.items()}, containers={})
    for name, series in groups.items():
        summary["containers"][name] = {
            "memory": peak(series, "bytes"),
            "cores": ratio(subtract(series, "cpu_us"), (series[-1]["at"] - series[0]["at"]) * 1e6)}
    summary["trend"] = []
    if data:
        summary["seconds"] = data[-1]["at"] - data[0]["at"]
        step = math.ceil(len(data) / 480)
        for i in range(0, len(data), step):
            bucket = data[i:i+step]
            summary["trend"].append([
                round(bucket[-1]["at"] - data[0]["at"], 2),
                *[peak(bucket, k) for k in ("cpu", "rss_mb", "db_active", "locks", "redis_ms",
                                             "ready", "outbox", "queued", "inflight", "outstanding", "due")]])
        summary["bucket"] = step
    return summary


def statements(rows):
    sql = []
    for r in rows:
        if not isinstance(r.get("shape"), str):
            continue
        shape = re.sub(r"'[^']*'|[0-9a-fA-F-]{24,}", "?", r["shape"])[:180]
        sql.append(dict(shape=shape, **{k: r.get(k) for k in ("calls", "mean_ms", "max_ms", "total_ms")}))
    slow = sorted(sql, key=lambda x: -(x["max_ms"] or 0))
    heavy = sorted(sql, key=lambda x: -(x["total_ms"] or 0))
    return heavy[:6] + [s for s in slow[:3] if s not in heavy[:6]]


def audit(raw):
    if not raw:
        return None
    required = ZERO + ("orders", "failed", "delivered", "canceled", "charged_mu", "authorized_mu",
                       "released_mu", "purchase_mu", "supplier_spend_mu", "unobserved_commit")
    missing = [k for k in required if raw.get(k) is None]
    alerts = [k for k in ZERO if raw.get(k)]
    if not missing:
        if raw["authorized_mu"] != raw["charged_mu"] + raw["released_mu"]:
            alerts.append("customer_equation")
        if raw["purchase_mu"] != raw["supplier_spend_mu"]:
            alerts.append("purchase_equation")
        if raw["orders"] != sum(raw[k] for k in ("delivered", "failed", "canceled", "pending")):
            alerts.append("order_equation")
    if raw.get("exception_cases") is None or any(x.get('open') is None for x in raw.get('exception_cases', [])):
        missing.append("open_exceptions")
    elif any(x['open'] for x in raw['exception_cases']):
        alerts.append("open_exceptions")
    if raw.get("unobserved_commit"):
        alerts.append("unobserved_commit")
    extra = ("tenants", "deadlocks", "events", "counts", "duration", "attempts", "throttled",
             "transfer_retries", "exception_cases", "ambiguous_requests", "rejected")
    return dict(**{k: raw[k] for k in (*required, *extra) if k in raw}, missing=missing, alerts=alerts)


def permit_windows(folder):
    """Second implementation of cap_limits.verify, using a binary search for
    the open left edge. Do not export any task/credential pseudonyms to HTML.
    """
    file, export = folder / "permits.csv.gz", folder / "limits.json"
    if not file.is_file() or not export.is_file():
        return None
    windows = (("account_60s", 1, 60, 120), ("key_60s", 2, 60, 60),
               ("key_1s", 2, 1, 10), ("same_job_5s", 3, 5, 1))
    values = {k: 0 for k, *_ in windows}
    errors = values.copy()
    times = defaultdict(list)
    shortest = None
    count = 0
    with gzip.open(file, "rt", newline="") as source:
        for row in csv.DictReader(source):
            identity = (row["scope"], row["key"], row["task"])
            moment = int(row["us"])
            count += 1
            for k, level, seconds, limit in windows:
                series = times[identity[:level]]
                if series and moment < series[-1]:
                    raise ValueError("non-monotonic permit ledger")
                if level == 3 and series:
                    gap = moment - series[-1]
                    shortest = gap if shortest is None else min(shortest, gap)
                n = len(series) - bisect_right(series, moment - seconds * 1_000_000) + 1
                values[k] = max(values[k], n)
                errors[k] += n > limit
            for level in range(1, 4):
                times[identity[:level]].append(moment)
    values.update(rows=count, shortest_gap_s=None if shortest is None else shortest / 1_000_000,
                  violations=sum(errors.values()))
    return dict(**values, matched=values == read(export), by_window=errors)


def category(group):
    if group.startswith(("mixed-", "trial-")):
        return "other"
    if re.search(r"(?:^|-)api[0-9]+", group):
        return "api"
    if re.fullmatch(r"(?:base|new|small)-s[0-9]+", group):
        return "accounts"
    if re.fullmatch(r"new-w[0-9]+", group):
        return "workers"
    if re.fullmatch(r"new-t[0-9]+", group):
        return "transfers"
    if group in ("inflight", "saturation"):
        return "inflight"
    return "soak" if group.startswith("soak") else "other"


def progress(folder):
    latest = {}
    for row in stream(existing(folder, "http/timeline.jsonl")):
        latest = row
    return latest


def read_stage(folder, results):
    group = folder.relative_to(results).parts[0]
    phase = read(folder / "phase.json")
    final, end = read(folder / "final.json"), read(folder / "end.json")
    summary = read(folder / "http/summary.json")
    before, after = phase.get("before", {}), final.get("stats") or end
    samples = list(stream(existing(folder, "resources.jsonl")))
    if not after and samples:
        after = samples[-1]
    elapsed = final.get("elapsed")
    changes = {k: delta(before, after, k) for k in COUNTERS}
    stats = resources(samples)
    workers = end.get("workers", {})
    worker_values = list(workers.values())
    stage = dict(
        id=folder.relative_to(results).as_posix(), group=group, kind=category(group),
        start=phase.get("started_at"), elapsed=elapsed,
        api=phase.get("apis", summary.get("api_count")),
        finished=bool(summary and final and end and not summary.get("interrupted")),
        before={k: before.get(k) for k in COUNTERS},
        last={k: after.get(k) for k in (*COUNTERS, "outbox", "inflight", "due")},
        changes=changes, per_s=ratio(changes["delivered"], elapsed),
        workers=workers, worker_cv=ratio(pstdev(worker_values), mean(worker_values)) if worker_values else None,
        stats=stats, runtime=runtime(read(folder / "runtime.json")),
        sql=statements(read(folder / "queries.json", [])))
    stage["http"] = {k: summary[k] for k in (*OPERATIONS, "duration_s", "elapsed_s", "peak_http",
                                              "workers", "tenants", "wall", "model", "seconds",
                                              "faults", "heavy_pct", "seed", "interrupted", "max_creates")
                     if k in summary}
    if not summary:
        stage["progress"] = progress(folder)
    return stage


def fault_rows(path):
    if path.suffix == ".jsonl":
        data = list(stream(path))
    else:
        data = read(path)
        if isinstance(data, dict):
            data = data.get("events", data.get("faults", [data]))
    if not isinstance(data, list):
        return []
    keys = ("at", "t", "time", "name", "event", "fault", "type", "phase", "action", "offset_s",
            "status", "result", "duration_s", "elapsed", "elapsed_s", "count", "ok", "reason",
            "matched", "verified", "attached", "confirmed", "drained", "tries", "recovered",
            "pid_changed", "new_process", "down_s", "disconnected", "new_worker_connections",
            "consumers_after")
    return [{k: item[k] for k in keys if isinstance(item.get(k), (str, int, float, bool))}
            for item in data if isinstance(item, dict)]


def compile_report(results, output, standalone=False):
    if not results.is_dir():
        raise ValueError("results directory is missing")
    files = {}

    def index(file):
        if file.is_file() and file.resolve().is_relative_to(results):
            files[file.relative_to(results).as_posix()] = (quote(file.relative_to(results).as_posix())
                if not standalone and output.parent == results else None)

    def allowed(path):
        return (path.resolve().is_relative_to(results)
                and re.fullmatch(r"[\w./-]+", path.relative_to(results).as_posix())
                and not {"interim", "prefinal", "smoke"}.intersection(path.relative_to(results).parts))

    folders = {p.parent for p in results.rglob("phase.json") if allowed(p)}
    folders.update(p.parent.parent for p in results.rglob("http/summary.json") if allowed(p))
    stages = []
    for folder in sorted(folders):
        if folder == results:
            continue
        stages.append(read_stage(folder, results))
        for stem in ("recovery.json","phase.json", "resources.jsonl", "http/summary.json", "http/events.csv",
                     "http/timeline.jsonl", "runtime.json", "queries.json", "end.json", "final.json"):
            index(existing(folder, stem))
    stages.sort(key=lambda s: (s["start"] or 0, s["id"]))
    audits, replays, faults = {}, {}, {}
    for path in sorted(results.rglob("audit.json")):
        if allowed(path):
            index(path)
            book = audit(read(path))
            if not book:
                continue
            original = path.with_name("orders.csv.gz")
            index(original)
            cooldown = path.with_name("cooldown.json")
            index(cooldown)
            if cooldown.exists():
                book["cooldown"] = read(cooldown, [])
            if original.is_file() and path.parent.name.startswith("soak"):
                successes = defaultdict(int)
                prices = defaultdict(int)
                with gzip.open(original, "rt", newline="") as fp:
                    for row in csv.DictReader(fp):
                        station = "Pokoo" if row["station"].startswith("POK") else "StarCreate"
                        prices[station] += int(row["purchase_mu"] or 0)
                        if row["status"] == "succeeded" and row["state"] == "succeeded":
                            successes[station] += 1
                book["site_orders"] = dict(successes)
                book["site_cost"] = dict(prices)
            if path.parent.name=="overload" and path.with_name("ambiguity.json").exists():
                import cap_ambiguity
                confirmation=cap_ambiguity.verify(path.parent)
                assert confirmation==read(path.with_name("ambiguity.json"))
                book["ambiguity"]={k:v for k,v in confirmation.items() if k!='confirmed'}
                if confirmation["committed"] and "unobserved_commit" in book["alerts"]:
                    book["alerts"].remove("unobserved_commit")
                for file in ("ambiguity.json","recovered.json","recovered2.json","drain2/end.json","drain2/runtime.json","drain2/queries.json","drain2/resources.jsonl"):
                    index(path.parent/file)
            if path.parent.name in ("trial-s100","overload"):
                for filename in ("end.json", "runtime.json", "queries.json", "resources.jsonl"):
                    index(path.parent / "drain" / filename)
                recovered = read(path.parent / ("drain2/end.json" if path.parent.name=="overload" else "drain/end.json"))
                book["drain"] = {k: recovered.get(k) for k in ("outstanding", "delivered")}
            index(path.with_name("permits.csv.gz"))
            index(path.with_name("limits.json"))
            limits = permit_windows(path.parent)
            if limits:
                book["limits"] = limits
                if not limits["matched"]:
                    book["alerts"].append("permit_summary")
                if limits["violations"]:
                    book["alerts"].append("permit_limit")
            elif book.get("attempts"):
                book["missing"].append("permit_windows")
            receipt = path.with_name("receipts.json")
            if receipt.exists():
                index(receipt)
                proof = read(receipt)
                book["receipts"] = proof
                for key in ("orphan", "missing", "duplicates"):
                    if proof.get(key) is None:
                        book["missing"].append("receipt_" + key)
                    elif proof[key]:
                        book["alerts"].append("receipt_" + key)
                if proof.get("remote") != proof.get("attached"):
                    book["alerts"].append("receipt_count")
            elif book.get("delivered"):
                book["missing"].append("receipts.json")
            audits[path.parent.relative_to(results).as_posix()] = book
    for mode in ("serial", "clock"):
        path = results / "replay" / f"{mode}-summary.json"
        if path.exists() and allowed(path):
            index(path)
            index(results / "replay" / f"{mode}.json")
            item = read(path)
            if item.get("mode") != f"serial_calibration_{mode}" or not item.get("strategies"):
                raise ValueError(f"unexpected {mode} replay summary")
            replays[mode] = item
    for path in sorted(results.rglob("*")):
        if not allowed(path) or not path.is_file():
            continue
        if path.name in ("injection.json","health.json","recovered-rate2.json","backlog.json", "fault_errors.json", "validation.json"):
            index(path)
        elif re.fullmatch(r"(?:faults?|events|injections?|receipt(?:[-_]\w+)?)(?:\.jsonl?)", path.name):
            index(path)
            faults[path.relative_to(results).as_posix()] = fault_rows(path)
    latest = max((s["start"] + (s["elapsed"] or s["stats"].get("seconds", 0))
                  for s in stages if s["start"]), default=None)
    import cap_steps, cap_pair
    capacity=cap_steps.compute(results)
    pair=cap_pair.compute(results) if 'soak-final' in audits and 'soak' in audits else None
    for extra in ('tests/go.jsonl','tests/before-retry-summary.json','tests/before-retry-go.jsonl','reverse/live/recovery.json','recomputed.json','pair.json','steps.json','tests/summary.json'):
        index(results/extra)
    recovery={k:read(results/k) for k in ("steady/recovered-rate2.json","save-retry/injection.json","reverse-stale/health.json") if (results/k).is_file()}
    return dict(recovery=recovery,capacity=capacity,pair=pair,stages=stages, audits=audits, replays=replays, faults=faults, files=files,
                observed=dt.datetime.fromtimestamp(latest).astimezone().isoformat(timespec="seconds") if latest else None)


def main():
    cli = argparse.ArgumentParser(description=__doc__)
    cli.add_argument("--standalone", action="store_true", help="show an evidence inventory without links")
    cli.add_argument("--results", type=Path, default=DEFAULT)
    cli.add_argument("--out", type=Path, help="defaults to <results>/report.html")
    cli.add_argument("--json", type=Path, help="optional aggregate JSON for offline analysis")
    args = cli.parse_args()
    results = args.results.resolve()
    output = (args.out or results / "report.html").resolve()
    if output.suffix.lower() != ".html":
        cli.error("--out requires an HTML path")
    if args.json and (args.json.suffix.lower() != ".json" or
                      args.json.exists() and args.json.name not in ("report-data.json", "report.json")):
        cli.error("choose a new .json file or report-data.json")
    data = compile_report(results, output, args.standalone)
    body = json.dumps(data, ensure_ascii=False, allow_nan=False, separators=(",", ":"))
    template = TEMPLATE.read_text(encoding="utf8")
    if template.count("<!--REPORT_DATA-->") != 1:
        raise ValueError("incompatible template")
    output.parent.mkdir(parents=True, exist_ok=True)
    tmp = output.with_suffix(".html.part")
    tmp.write_text(template.replace("<!--REPORT_DATA-->", body.replace("<", "\\u003c")), encoding="utf8")
    tmp.replace(output)
    if args.json:
        args.json.parent.mkdir(parents=True, exist_ok=True)
        args.json.write_text(body + "\n", encoding="utf8")
    print(f"{len(data['stages'])} stages, {len(data['audits'])} audits, {len(data['replays'])} matched replays -> {output}")


if __name__ == "__main__":
    main()
