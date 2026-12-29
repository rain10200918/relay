"""Independently audit capramp summaries, including raw or gzip-compressed CSV."""
import argparse
from collections import Counter
import csv
import gzip
import json
import math
from pathlib import Path
import sys


def pct(counts, p):
    rank = (sum(counts.values()) * p + 99) // 100
    for k in sorted(counts):
        rank -= counts[k]
        if rank <= 0:
            return k / 1000
    return 0.0


class Schedule:
    """Check the fixed offered clock and worker releases in sequence order.

    A response can finish later than a subsequent skip or response. Keep
    just the as-yet noncontiguous suffix rather than every request.
    """
    def __init__(self, op, summary):
        self.ns = summary["duration_ns"]
        self.rate = summary[op]["target_qps"]
        self.budget = summary["max_lag_us"]
        burst = summary.get("query_burst", 1)
        if type(burst) is not int or not 1 <= burst <= 4 or (burst > 1 and not self.budget):
            raise ValueError("invalid query burst")
        cap = {"create": summary["max_creates"], "query": 0, "cancel": summary["cancel_cap"]}[op]
        if (self.ns <= 0 or not math.isclose(self.ns / 1e9, summary["duration_s"], rel_tol=1e-14)
                or not 0 <= self.rate <= 20_000 or cap < 0
                or self.budget != 0 and not 1_000 <= self.budget <= 10_000_000
                or summary["pacing"] != ("bounded" if self.budget else "strict")):
            raise ValueError("bad pace or window")
        if self.rate:
            if op == "cancel" and not cap:
                raise ValueError("missing cancel targets")
            # Find first excluded slot independently of the driver summary.
            low, high = 0, cap or self.ns // 50_000 + 1
            while low < high:
                mid = (high + low) // 2
                if mid * 1e9 / self.rate < self.ns:
                    low = mid + 1
                else:
                    high = mid
            self.planned = low
            self.period = math.ceil(min(self.ns, 8e8 / self.rate))
        else:
            self.planned = 0
            self.period = 0
        self.slack = 1_000_000 if self.rate >= 500 else 0
        if op == "query" and burst > 1:
            self.slack = (burst - 1) * self.period
        self.previous = 0
        self.next = self.release = self.after = self.uncertain = 0
        self.pending = {}

    def add(self, row):
        seq, due, start = (int(row[k]) for k in ("seq", "due_us", "start_us"))
        if not self.next <= seq < self.planned or seq in self.pending:
            raise ValueError("duplicate or unscheduled offer")
        if due != int(seq * 1e9 / self.rate) // 1_000:
            raise ValueError("changed due timestamp")
        self.pending[seq] = (due, start)
        while self.next in self.pending:
            due, start = self.pending.pop(self.next)
            self.next += 1
            if start < 0:
                continue
            ns = start * 1_000
            self.after += ns >= self.ns
            self.uncertain += ns < self.ns <= ns+999
            if self.budget:
                # CSV times truncate at the microsecond. Propagate the
                # earliest feasible release, never round each gap down.
                earliest = max(ns, self.previous, self.release - self.slack)
                deadline = int((self.next - 1) * 1e9 / self.rate) + self.budget * 1_000
                if earliest > ns + 999 or earliest >= deadline:
                    raise ValueError("release exceeded pacing or catch-up bound")
                self.previous = earliest
                self.release = max(earliest, self.release) + self.period

    def finish(self, stats, expected, interrupted):
        if self.pending or not interrupted and self.next != self.planned:
            raise ValueError("missing events for planned sequence")
        after = expected["post_window_sent"]
        if not self.after <= after <= self.after + self.uncertain:
            raise ValueError("incorrect number of releases past window")
        stats.update(planned=self.planned, missed=self.planned-stats["sent"],
                     unprocessed=self.planned-self.next, post_window_sent=after)


class Operation:
    def __init__(self):
        self.skipped, self.status, self.errors, self.states = (Counter() for _ in range(4))
        self.latency, self.ok_latency, self.lag = (Counter() for _ in range(3))
        self.planned_latency = Counter()
        self.before, self.edge = 0, 0

    def add(self, row, window_us):
        start, end, due, latency = [int(row[k]) for k in ("start_us", "end_us", "due_us", "latency_us")]
        error = row["error"]
        if start < 0:
            if (start, end, latency, row["code"]) != (-1, -1, -1, "0") or not error:
                raise ValueError("bad skip record")
            self.skipped[error] += 1
            return
        # Timestamps and durations are independently truncated to microseconds.
        if not (0 <= due <= start <= end and 0 <= end - start - latency <= 1 and latency >= 0):
            raise ValueError("inconsistent monotonic times")
        self.lag[start - due] += 1
        self.planned_latency[end - due] += 1
        self.latency[latency] += 1
        self.status[row["code"]] += 1
        if error:
            self.errors[error] += 1
            return
        expected = "200" if row["op"] == "query" else "202"
        if row["code"] != expected or not row["state"]:
            raise ValueError("inconsistent successful reply")
        self.states[row["state"]] += 1
        self.ok_latency[latency] += 1
        self.before += end < window_us
        self.edge += end == window_us

    def result(self, elapsed, detailed=False):
        sent, ok, dropped = (sum(c.values()) for c in (self.latency, self.ok_latency, self.skipped))
        out = dict(scheduled=sent + dropped, sent=sent, ok=ok, dropped=dropped,
                   skipped=self.skipped, status=self.status, errors=self.errors, states=self.states,
                   error_pct=100 * (sent - ok) / max(1, sent), ok_qps=ok / elapsed)
        for p in (50, 95, 99):
            out[f"p{p}_ms"] = pct(self.latency, p)
            out[f"ok_p{p}_ms"] = pct(self.ok_latency, p)
            if detailed:
                out[f"planned_p{p}_ms"] = pct(self.planned_latency, p)
        if detailed:
            out.update(start_lag_max_ms=max(self.lag, default=0) / 1000,
                       late_100ms=sum(n for k, n in self.lag.items() if k > 100_000))
        return out


def check(folder):
    reported = json.loads((folder / "summary.json").read_text())
    path = folder / "events.csv"
    events = path.open(newline="") if path.exists() else gzip.open(folder / "events.csv.gz", "rt", newline="")
    ops = {op: Operation() for op in ("create", "query", "cancel")}
    if reported.get("timing_version", 1) not in (1,2):
        raise ValueError("unsupported driver format")
    detailed = reported.get("timing_version") == 2
    clocks = {op: Schedule(op, reported) for op in ops} if detailed else {}
    duration = reported["duration_s"]
    end_us = reported.get("duration_ns", round(duration * 1e9)) // 1000
    with events:
        for row in csv.DictReader(events):
            ops[row["op"]].add(row, end_us)
            if detailed:
                clocks[row["op"]].add(row)
    result, errors = {}, []
    for op, records in ops.items():
        expected = reported[op]
        actual = records.result(reported["elapsed_s"], detailed=detailed)
        if detailed:
            clocks[op].finish(actual, expected, reported["interrupted"])
        for key, value in actual.items():
            same = (math.isclose(value, expected[key], rel_tol=1e-12)
                    if isinstance(value, float) else dict(value) == expected[key]
                    if isinstance(value, Counter) else value == expected[key])
            if not same:
                errors.append(f"{op}.{key}")
        # For older runs as well, retain the single-microsecond ambiguity at
        # the window boundary rather than charging those responses to drain.
        low, high = records.before, records.before + records.edge
        actual["window_ok_range"] = [low, high]
        if not low <= expected["window_ok"] <= high:
            errors.append(f"{op}.window_ok")
        if not math.isclose(expected["window_ok"] / duration, expected["window_ok_qps"], rel_tol=1e-12):
            errors.append(f"{op}.window_ok_qps")
        for p in (95, 99):
            field = f"start_lag_p{p}_ms"
            delta = pct(records.lag, p) - expected[field]
            if not -1e-9 <= delta <= (1e-9 if detailed else .001000001):
                errors.append(f"{op}.{field}")
        result[op] = actual
    return dict(directory=str(folder), passed=not errors, mismatches=errors, **result)


def main():
    cli = argparse.ArgumentParser(description=__doc__)
    cli.add_argument("directories", type=Path, nargs="+", help="directories containing summary.json and events.csv[.gz]")
    failed = False
    for directory in cli.parse_args().directories:
        result = check(directory)
        failed |= not result["passed"]
        print(json.dumps(result, sort_keys=True))
    return int(failed)


if __name__ == "__main__":
    sys.exit(main())
