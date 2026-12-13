## Decisions

First pages start bounded keyword and vector retrieval concurrently. Ranks begin at one. Each video's first occurrence in a successful lane contributes weight divided by the sum of the constant and rank. Missing lanes contribute zero. Filter by cosine before assigning vector ranks. Sort by total descending then ID descending. A successful empty lane differs from a failed lane.

The requested mode scopes the cursor. The snapshot pins actual mode, reason, ranked IDs, text fingerprints for keyword contributions and content revisions for vector contributions. Load current cards and validate both proofs when present. Model changes expire vector-backed pages. Ordinary index refresh preserves the old order. Redis admission limits and the 200 candidate cap still apply.

## Measurement and costs

The expanded offline track uses no provider. The small track pins the original 24 document hashes and nine queries from the tuning set. Capture C inside D to pay once per query. No quality credit for fallback, incomplete coverage or mock rankings. A separate scorer reads frozen judgments after retrieval. Human revisions use a separate file. See docs/benchmarks/hybrid.md for assumptions and limits.

## Rollout

Deploy APIs before exposing the Web selector. Keep semantic calls disabled unless separately authorized. Revert the selector first on rollback. Existing snapshots expire in five minutes.
