"""Aggregate from raw request latencies, in the directory with measurements.jsonl.gz."""
import csv
import gzip
import json
import math
import sys
from collections import defaultdict

groups = defaultdict(list)
with gzip.open("measurements.jsonl.gz", "rt") as source:
    for r in map(json.loads, source):
        groups[r["Mode"], r["Clients"], r["Version"]].append(r)

writer = csv.writer(sys.stdout, lineterminator="\n")
timers = "Index PageR PageW CardR CardW StatR StatW SQLus Pullus Pageus SleepUs DialSleepUs".split()
writer.writerow(["mode", "clients", "version", "n", "rps", "p95_ms", "p99_ms",
                 "error_pct", "wrong_pct", "redis_calls", "redis_per_req", "sql_per_req",
                 "mysql_peak", "mysql_waits", "mysql_wait_ms", "redis_waits", "redis_wait_ms",
                 "redis_timeouts", "dials", "retry_sleeps", "dial_sleeps", "mean_ms",
                 *[name + "_ms_req" for name in timers]])
for (mode, clients, variant), runs in sorted(groups.items()):
    def total(name):
        return sum(r[name] for r in runs)
    n = total("N")
    us = sorted(i[0] for r in runs for i in r["Detail"])
    assert len(us) == n
    calls = sum(s["Calls"] for r in runs for s in r["Server"].values())
    writer.writerow([mode, clients, variant, n, round(n * 1e6 / total("Elapsed"), 2),
                     *[us[math.ceil(n * p / 100) - 1] / 1000 for p in (95, 99)],
                     100 * total("Errors") / n, 100 * total("Wrong") / n, calls,
                     round(calls/n, 4), round(total("SQL")/n, 4), max(r["MaxInUse"] for r in runs),
                     total("WaitCount"), total("WaitUs") / 1000, total("RedisWait"),
                     total("RedisWaitUs") / 1000, total("RedisTimeout"), total("Dials"),
                     total("Sleeps"), total("DialSleeps"), round(sum(us)/n/1000, 4),
                     *[round(total(k)/n/1000, 4) for k in timers]])
