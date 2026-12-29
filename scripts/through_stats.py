"""Offline statistics for one Watch interval (including drain if sampled)."""

import gzip
import json
import math
import re
from pathlib import Path
from statistics import mean


ROLES = ("api", "admin", "worker", "transfer")
# pg_stat_statements shapes are normalized, redacted and truncated. Both
# pricedRoutes revisions begin with the task input duration aggregation.
ROUTE = re.compile(
    r"^\s*with\s+inputs\s+as\s+(?:materialized\s+)?\(\s*select\s+"
    r"coalesce\s*\(\s*array_agg\s*\(\s*\(\s*v\.metadata\s*->>",
    re.I,
)


def _read(path, default):
    return json.loads(path.read_text(encoding="utf-8")) if path.is_file() else default


def _samples(path):
    if not path.is_file():
        path = path.with_suffix(".jsonl.gz")
    if not path.is_file():
        return
    opener = gzip.open if path.suffix == ".gz" else open
    with opener(path, "rt", encoding="utf-8") as f:
        for line in f:
            if line.strip():
                try:
                    yield json.loads(line)
                except ValueError:
                    if line.endswith("\n"):  # live file may have an unfinished tail
                        raise


def _values(rows, key):
    return [r[key] for r in rows if type(r.get(key)) in (int, float)]


def _peak(rows, key):
    return max(_values(rows, key), default=None)


def _divide(value, divisor):
    if value is not None and divisor:
        return value / divisor


def _counter(streams, *keys):
    # Separate cumulative counters for each PID. One point is not a delta.
    total = None
    for stream in streams:
        points = [sum(r[k] for k in keys) for r in stream
                  if all(r.get(k) is not None for k in keys)]
        if len(points) >= 2:
            total = (total or 0) + sum(max(0, b - a) for a, b in zip(points, points[1:]))
    return total


def _runtime(data):
    apps, workers = [], []
    for name, stream in data.items():
        match = re.fullmatch(r"cap_(api|admin|worker|transfer)_\d+", name)
        if match and stream:
            apps.append(stream)
            if match[1] == "worker":
                workers.append(stream)
    count = _counter(workers, "acquires")
    pool_ms = _divide(_counter(workers, "acquire_ns"), 1e6)
    claim_ms = _divide(_counter(workers, "poll_claim_wait_ns"), 1e6)
    finish_ms = _divide(_counter(workers, "poll_finish_wait_ns"), 1e6)
    gate_ms = _divide(_counter(workers, "poll_claim_wait_ns", "poll_finish_wait_ns"), 1e6)
    # Legacy Workers had no gate. Leave their gate metrics unobserved, but
    # count the pool alone for the before/after acquisition latency.
    legacy = not any("poll_claim_waits" in r or "poll_claim_wait_ns" in r
                     for stream in workers for r in stream)
    combined = pool_ms if legacy else None
    if pool_ms is not None and gate_ms is not None:
        combined = pool_ms + gate_ms
    return dict(
        pool_waits=_counter(workers, "waits"), acquires=count, pool_ms=pool_ms,
        pool_avg_ms=_divide(pool_ms, count), pool_canceled=_counter(workers, "cancel"),
        gate_waits=_counter(workers, "poll_claim_waits", "poll_finish_waits"),
        gate_ms=gate_ms, gate_claim_ms=claim_ms, gate_finish_ms=finish_ms,
        combined_avg_ms=_divide(combined, count), gc=_counter(apps, "gc"),
        gc_pause_ms=_divide(_counter(apps, "pause_ns"), 1e6),
    )


def _routes(queries):
    rows = [r for r in queries if ROUTE.search(r.get("shape", ""))]
    calls = sum(r["calls"] for r in rows) if rows else None
    total = sum(r["total_ms"] for r in rows) if rows else None
    return dict(route_calls=calls, route_total_ms=total, route_ms=_divide(total, calls),
                route_max_ms=_peak(rows, "max_ms"))


def _resources(samples):
    cpu, rss = [], []
    for row in samples:
        # Sum app roles at each timestamp, excluding simulators and load drivers.
        processes = [v for k, v in row.get("ps", {}).items() if k in ROLES]
        if values := _values(processes, "cpu"):
            cpu.append(round(sum(values), 2))
        if values := _values(processes, "rss_kb"):
            rss.append(sum(values) / 1024)
    redis = sorted(_values(samples, "redis_ms"))
    load = _values(samples, "load")
    mq = _values((r["mq"] for r in samples if r.get("mq")), "ready")
    result = dict(
        samples=len(samples), load_mean=mean(load) if load else None,
        cpu_peak=max(cpu, default=None), rss_peak_mib=max(rss, default=None),
        redis_samples=len(redis), mq_samples=len(mq), mq_peak=max(mq, default=None),
        redis_p95=redis[math.ceil(len(redis) * .95) - 1] if redis else None,
        redis_p99=redis[math.ceil(len(redis) * .99) - 1] if redis else None,
        session_peak=_peak(samples, "db_sessions"), active_peak=_peak(samples, "db_active"),
        lock_peak=_peak(samples, "locks"), due_peak=_peak(samples, "due"),
        transfer_peak=_peak(samples, "transferring"), outbox_peak=_peak(samples, "outbox"),
        queued_peak=_peak(samples, "queued"), inflight_peak=_peak(samples, "inflight"),
        outstanding_peak=_peak(samples, "outstanding"),
    )
    for role in ("pg", "mq", "s3"):
        boxes = []
        for row in samples:
            box = row.get(role + "_container")
            if role == "s3" and not box:
                box = row.get("seaweed_container")
            if box:
                boxes.append(dict(box, at=row.get("at")))
        result[role + "_peak_mib"] = _divide(_peak(boxes, "bytes"), 1024 ** 2)
        usage = [r for r in boxes if r.get("cpu_us") is not None and r["at"] is not None]
        elapsed = usage[-1]["at"] - usage[0]["at"] if len(usage) > 1 else None
        result[role + "_mean_cores"] = _divide(_divide(_counter([usage], "cpu_us"), 1e6), elapsed)
    return result


def stats(folder: Path) -> dict:
    """Read a single stage, returning None for unobserved gauges or rates."""
    folder = Path(folder)
    return {
        **_routes(_read(folder / "queries.json", [])),
        **_runtime(_read(folder / "runtime.json", {})),
        **_resources(list(_samples(folder / "resources.jsonl"))),
        "worker_distribution": _read(folder / "end.json", {}).get("workers") or None,
    }


if __name__ == "__main__":
    import sys

    for arg in sys.argv[1:]:
        print(json.dumps(dict(folder=arg, **stats(Path(arg))), ensure_ascii=False, allow_nan=False))
