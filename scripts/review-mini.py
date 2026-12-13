"""Validate frozen inputs and export an unranked review sheet. No network access."""
import csv
import hashlib
from collections import Counter
from pathlib import Path
import sys

root = Path(__file__).resolve().parents[1] / 'docs/benchmarks'
base = root / 'hybrid'
for line in (base/'frozen.sha256').read_text().splitlines():
    digest, name = line.split()
    if hashlib.sha256((base/name).read_bytes()).hexdigest() != digest:
        raise ValueError(f'Frozen input changed: {name}')


def rows(path):
    with path.open(encoding='utf-8') as f:
        return list(csv.reader(f, delimiter='\t'))


docs = rows(root/'search/videos.tsv') + rows(base/'extra.tsv')
qs, grades = rows(base/'queries.tsv')[1:], rows(base/'review.tsv')
if [int(v[0]) for v in docs] != list(range(1, 33)) or len(set(v[1] for v in docs)) != 32:
    raise ValueError('document IDs or titles')
if [int(q[0]) for q in qs] != list(range(1, 77)) or len(set(q[3] for q in qs)) != 76:
    raise ValueError('query IDs or texts')
if grades[0][3:] != list(map(str, range(1, 33))) or len(grades) != 77:
    raise ValueError('review shape')
original = rows(root/'search/candidates.tsv')
if len(original) != 33:
    raise ValueError('original manifest')
mini = {1, 16, 22, *range(34, 40)}
# Review prompts refer only to the text and task, never to ranks or scores.
notes = {
    1: 'Go 语言主题与仅使用 Go 的案例是否都高度相关',
    5: '通用互斥锁与缓存击穿中的锁示例是否同级',
    13: 'AI 范围较宽，向量排序是否属于目标',
    20: '事务可见性和死锁重试的主题深度',
    22: '缓存一致性与数据结构是否都满足缓存条件',
    28: '分别判断发布确认与消费确认',
    34: '互斥概念与锁的应用示例是否同级',
    35: '只介绍等待完成是否能帮助保护共享计数器',
    36: '区分多个键过期与单个热点键过期',
    37: '客户端超时能否满足 Go 和远程调用两个条件',
    38: '区分不存在的记录和密集过期',
    41: '区分单个热键与批量过期',
    42: '区分引用传参和所有权转移',
    53: '区分 gRPC 截止时间与 HTTP 响应超时',
    58: '区分隔离级别与 MVCC 实现机制',
    62: '区分本地写入与消息到达代理两个故障窗口',
    64: '必须讲互斥锁还是只需介绍并发',
    67: '区分生产者与消费者的确认',
    70: '注意否定条件',
    71: '只提 Redis 能否回答过滤器计算问题',
}
counts, subset = Counter(), Counter()
records = []
for (qid, split, kind, query), (rid, text, source, *labels) in zip(qs, grades[1:], strict=True):
    i = int(qid)
    if (qid, query, 'AI生成，未经人工复核') != (rid, text, source) or split != ('tune' if i <= 44 else 'test'):
        raise ValueError(qid)
    if len(labels) != 32 or not set(labels) <= {'0', '1', '2'}:
        raise ValueError(qid)
    if i <= 33:
        oq, positives = original[i-1]
        if oq != query or {str(j) for j, g in enumerate(labels[:24], 1) if g != '0'} != {v for v in positives.split(',') if v.isdigit()}:
            raise ValueError(f'original labels changed: {qid}')
    counts.update(labels)
    if i in mini:
        subset.update(labels[:24])
    for (vid, title, desc), grade in zip(docs, labels, strict=True):
        records.append([split, kind, qid, query, vid, title, desc, int(i in mini and int(vid) <= 24),
                        notes.get(i, '-'), grade, source, '', '', '', '', '未复核'])
print('all', counts, 'mini', subset)
texts = ['\n'.join([t.strip(), d.strip()]) for _, t, d in docs[:24]]
queries = [q for i, _, _, q in qs if int(i) in mini]
for name, part in [('D1', texts[:8]), ('D2', texts[8:16]), ('D3', texts[16:]), ('Q', queries)]:
    print(name, 'rows/chars/bytes/max bytes', len(part), sum(map(len, part)),
          sum(len(s.encode()) for s in part), max(len(s.encode()) for s in part))
if len(sys.argv) == 2:
    with Path(sys.argv[1]).open('x', encoding='utf-8-sig', newline='') as f:
        tsv = csv.writer(f, delimiter='\t', lineterminator='\n')
        tsv.writerow('split 类型 QID 查询 VideoID 标题 描述 小样本 复核提示 AI候选等级 来源 人工等级 复核人 日期 备注 状态'.split())
        tsv.writerows(records)
