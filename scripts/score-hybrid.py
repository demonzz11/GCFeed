"""Offline scoring only. The retrievers never receive relevance judgments."""
import csv
import hashlib
import json
import math
import statistics
import sys
from collections import defaultdict
from pathlib import Path

ROOT = Path(__file__).resolve().parents[1] / "docs/benchmarks/hybrid"
for line in (ROOT / "frozen.sha256").read_text().splitlines():
    expected, name = line.split()
    if hashlib.sha256((ROOT / name).read_bytes()).hexdigest() != expected:
        raise ValueError(f"frozen fixture changed: {name}")


def table(path):
    with path.open(encoding="utf-8") as f:
        return list(csv.DictReader(f, delimiter="\t"))


def percentile(values, p):
    if not values:
        return "-"
    return f"{sorted(values)[math.ceil(p * len(values)) - 1] / 1e6:.6f}"


def dcg(grades):
    return sum((2**g - 1) / math.log2(i + 2) for i, g in enumerate(grades))


def metrics(grades, results):
    positive = {i for i, grade in grades.items() if grade > 0}
    positions = [k for k, doc in enumerate(results, 1) if doc in positive]
    gains = [grades[i] for i in results]
    ideal = sorted(grades.values(), reverse=True)[:10]
    return [len(positive.intersection(results[:k])) / len(positive) for k in (5, 10)] + [
        1 / positions[0] if positions else 0, dcg(gains) / dcg(ideal)
    ]


def failure(arm, result, grades, rankings, unsupported):
    if unsupported:
        return "unsupported_input"
    positive = {i for i, g in grades.items() if g}
    if not positive:
        return "false_positive" if result else ""
    missed = positive.difference(result)
    if arm == "D":
        parents = set(rankings["A"][:10] + rankings["C"][:10])
        if missed.intersection(parents):
            return "fusion_displacement"
        if missed:
            return "missed_by_both_routes"
    if missed:
        return {"A": "literal_miss", "B": "hash_miss_or_floor", "C": "semantic_miss_or_floor"}[arm]
    if metrics(grades, result)[3] < 1 - 1e-10:
        return "ordering"
    return "extra_irrelevant" if set(result) - positive else ""


path = Path(sys.argv[1])
mode = path.stem
mini = mode in ("mock-24", "paid-24")
n = 24 if mini else 32
questions = {int(q["qid"]): q for q in table(ROOT / "queries.tsv")}
labels = table(Path(sys.argv[2]) if len(sys.argv) > 2 else ROOT / "review.tsv")
if len(labels) != len(questions) or len({r["qid"] for r in labels}) != len(questions):
    raise ValueError("incomplete or duplicate labels")
truth = {}
for row in labels:
    qid = int(row["qid"])
    if qid in truth or questions[qid]["query"] != row["query"]:
        raise ValueError(f"query mismatch {qid}")
    if any(row.get(str(i)) not in {"0", "1", "2"} for i in range(1, n + 1)):
        raise ValueError(f"missing judgment: {qid}")
    truth[qid] = {i: int(row[str(i)]) for i in range(1, n + 1)}

ids = {1, 16, 22, *range(34, 40)} if mini else set(questions)
arms = {"A", "B"}
if mini:
    arms.update({"C_mock", "D_mock"} if mode == "mock-24" else {"C", "D"})
ranks = defaultdict(dict)
timings = defaultdict(list)
seen = set()
status = {}
for line in path.read_text().splitlines():
    row = json.loads(line)
    qid, arm = row["QID"], row["Arm"]
    key = (qid, arm)
    run = (*key, row["Round"])
    if run in seen or row["Status"] not in {"ok", "unsupported"}:
        raise ValueError(f"duplicate or invalid row: {run}")
    seen.add(run)
    if row["Corpus"] != n or row["Covered"] != n:
        raise ValueError(f"incomplete index: {key}")
    candidates = row["IDs"]
    result = candidates[:10]
    if len(set(candidates)) != len(candidates) or any(i not in truth[qid] for i in candidates):
        raise ValueError(f"invalid candidate: {key}")
    if ranks[qid].setdefault(arm, result) != result or status.setdefault(key, row["Status"]) != row["Status"]:
        raise ValueError(f"inconsistent ranking: {key}")
    if row["Status"] == "ok":
        timings[key].append(row["Nanoseconds"])

if seen != {(i, arm, r) for i in ids for arm in arms for r in range(1, 2 if mini else 6)}:
    raise ValueError("missing or unexpected measurements")

details, groups = [], defaultdict(list)
for i in sorted(ids):
    q, grades = questions[i], truth[i]
    for arm in sorted(arms):
        if arm.endswith("_mock"):
            continue  # exercise the pipeline without producing spurious quality scores
        result = ranks[i][arm]
        invalid = status[i, arm] != "ok"
        issues = failure(arm, result, grades, ranks[i], invalid)
        if issues:
            details.append([i, q["split"], q["category"], arm, q["query"], issues,
                            ",".join(f"{k}:{v}" for k, v in grades.items() if v), ",".join(map(str, result)) or "-"])
        for split, category in (("all", "all"), (q["split"], "all"), (q["split"], q["category"])):
            groups[split, category, arm].append(i)

with path.with_suffix(".failures.tsv").open("x", encoding="utf-8") as f:
    out = csv.writer(f, delimiter="\t", lineterminator="\n")
    out.writerow("qid split category arm query diagnostic related top10".split())
    out.writerows(details)
with path.with_suffix(".summary.tsv").open("x", encoding="utf-8") as f:
    out = csv.writer(f, delimiter="\t", lineterminator="\n")
    out.writerow("split category arm positive negative unsupported recall5 recall10 mrr10 ndcg10 reject p50_ms p95_ms coverage".split())
    for (split, category, arm), qids in sorted(groups.items()):
        positives = [i for i in qids if any(truth[i].values())]
        negatives = set(qids) - set(positives)
        score = [metrics(truth[i], ranks[i][arm]) for i in positives]
        avg = [f"{statistics.mean(x):.6f}" for x in zip(*score)] if score else ["-"] * 4
        refused = sum(status[i, arm] == "ok" and not ranks[i][arm] for i in negatives)
        times = [t for i in qids for t in timings[i, arm]]
        out.writerow([split, category, arm, len(positives), len(negatives),
                      sum(status[i, arm] != "ok" for i in qids), *avg,
                      f"{refused}/{len(negatives)}" if negatives else "-",
                      percentile(times, .5), percentile(times, .95), f"{n}/{n}"])

# 3.3.1 optional HTTP profile. Preserve the original 3.3 files and metrics.
if mini and (path.parent / "http.jsonl").exists():
    samples = [json.loads(line) for line in (path.parent / "http.jsonl").read_text().splitlines()]
    expected = {("A", "normal"), ("B", "normal"), ("D", "first_query"), ("D", "replay")}
    if mode == "paid-24":
        expected.add(("C", "replay"))
    http = {}
    for row in samples:
        i, arm, phase = row["qid"], row["arm"], row["phase"]
        key = i, arm, phase
        actual = arm + "_mock" if row["actual"] == "hybrid_mock" else arm
        if key in http or (row["ids"] or [])[:10] != ranks[i][actual]:
            raise ValueError(f"unexpected HTTP ranking: {key}")
        http[key] = row
    if set(http) != {(i, arm, phase) for i in ids for arm, phase in expected}:
        raise ValueError("incomplete HTTP trial")
    # One row per query per real arm, including empty returns.
    with path.with_suffix(".queries.tsv").open("x", encoding="utf-8") as f:
        out = csv.writer(f, delimiter="\t", lineterminator="\n")
        out.writerow("qid query arm grades top10 recall5 recall10 precision5 mrr10 ndcg10 reject local_ms http_phase http_ms first_query_http_ms provider_ms".split())
        for i in sorted(ids):
            pos = {k: g for k, g in truth[i].items() if g}
            for arm in sorted(arms - {"C_mock", "D_mock"}):
                got = ranks[i][arm]
                vals = ["-"] * 5
                if pos:
                    scores = metrics(truth[i], got)
                    scores.insert(2, len(pos.keys() & set(got[:5])) / 5)
                    vals = [f"{v:.6f}" for v in scores]
                phase = "normal" if arm in "AB" else "replay"
                first = http.get((i, arm, "first_query"))
                out.writerow([i, questions[i]["query"], arm, ",".join(f"{k}:{v}" for k, v in pos.items()) or "-",
                              ",".join(map(str, got)) or "-", *vals, "-" if pos else int(not got),
                              percentile(timings[i, arm], .5), phase,
                              percentile([http[i, arm, phase]["http_ns"]], .5),
                              percentile([first["http_ns"]], .5) if first else "-",
                              percentile([first["provider_ns"]], .5) if first else "-"])
    with path.with_suffix(".profile.tsv").open("x", encoding="utf-8") as f:
        out = csv.writer(f, delimiter="\t", lineterminator="\n")
        out.writerow("arm precision5 http_phase http_p50_ms http_p95_ms first_http_p50_ms first_http_p95_ms provider_p50_ms provider_p95_ms".split())
        for arm in sorted(arms - {"C_mock", "D_mock"}):
            positive = [i for i in ids if any(truth[i].values())]
            precision = statistics.mean(sum(bool(truth[i][j]) for j in ranks[i][arm][:5]) / 5 for i in positive)
            phase = "normal" if arm in "AB" else "replay"
            normal = [http[i, arm, phase]["http_ns"] for i in ids]
            first = [http[i, arm, "first_query"] for i in ids if (i, arm, "first_query") in http]
            durations = [normal, [r["http_ns"] for r in first], [r["provider_ns"] for r in first]]
            out.writerow([arm, f"{precision:.6f}", phase, *[percentile(arr, p) for arr in durations for p in (.5, .95)]])
