"""Score frozen search responses without sending labels to the retriever."""
import csv
import math
import statistics
import sys
from pathlib import Path

root = Path(__file__).resolve().parents[1] / "docs/benchmarks/search"
raw = Path(sys.argv[1]) if len(sys.argv) > 1 else root / "raw.tsv"
labels = Path(sys.argv[2]) if len(sys.argv) > 2 else root / "candidates.tsv"
with labels.open(encoding="utf-8") as f:
    truth = {q: set(map(int, ids.split(","))) if ids != "-" else set()
             for q, ids in csv.reader(f, delimiter="\t")}
responses = {}
times = []
with raw.open(encoding="utf-8") as f:
    for row in csv.DictReader(f, delimiter="\t"):
        times.append(int(row["us"]))
        ids = list(map(int, row["ids"][1:-1].split()))
        if len(set(ids)) != len(ids) or responses.setdefault(row["query"], ids) != ids:
            raise ValueError(f"duplicate or unstable ranking: {row}")
if responses.keys() != truth.keys():
    raise ValueError("Query sets do not match")

def dcg(ranks):
    return sum(1 / math.log2(rank + 1) for rank in ranks)

scores = []
empty = []
print(f"Labels: {labels.name}")
for q, relevant in truth.items():
    result = responses[q][:10]
    if not relevant:
        empty.append(not result)
        continue
    hits = [i for i, item in enumerate(result, 1) if item in relevant]
    scores.append((len(hits) / len(relevant), 1 / hits[0] if hits else 0,
                   dcg(hits) / dcg(range(1, min(len(relevant), 10) + 1))))
    if set(result) != relevant:
        print(q, "expected", sorted(relevant), "returned", result)

for name, values in zip(["Recall@10", "MRR@10", "nDCG@10"], zip(*scores)):
    print(f"{name}={statistics.mean(values):.6f}")
print(f"positive={len(scores)} correct_empty={sum(empty)}/{len(empty)} requests={len(times)}")
times.sort()
for p in [50, 95]:
    print(f"P{p}={times[math.ceil(len(times) * p / 100) - 1] / 1000:.3f}ms")
