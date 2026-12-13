# GCFeed 3.3 混合检索验收

2026-12-13，Linux amd64，Go 1.27.5，隔离 Docker MySQL 8.4、Redis 7.4、RabbitMQ 3.13。仅测标题和描述。所有新增视频是评估用元数据。没有导入历史压测库，没有调用收费模型。C、D 的真实质量、时延、Token 和账单仍待验收。

## 结论与数据

**AI 生成候选标签，未经人工复核。** 冻结验收集上 B 找到更多相关候选，也产生更多无关推荐。A 在自然语言问题上的短板明显。两者都漏掉全部五个同义表达和五个改写问题。现有数据无法判断真实语义模型或 RRF 能否改善这些结果。保留关键词默认入口。

保留原 [24 条教学视频](search/videos.tsv) 和 [33 条查询及原始候选标签](search/candidates.tsv)，来源描述见 [3.1 报告](search.md)。加入 [8 条测试元数据](hybrid/extra.tsv) 和 43 条查询。[查询清单](hybrid/queries.tsv) 前 33 条的文本和原 24 篇内的正例集合不变。共 76 条，1–44 为 tune，45–76 为 test。验收集刻意增加困难问题，两组难度不同。不得用 test 的结果调权或改标签。

[人工复核底表](hybrid/review.tsv) 的行是查询，数字列是视频 ID，2432 个单元格都有 AI 候选判定。0 无关，1 部分相关，2 高度相关。结合标题和描述独立复核，尤其留意故障描述有多种合理解释及近义负例。先复制底表，在副本记录来源、复核人和日期，保留未审行的来源。不要直接改动[测量前冻结的文件](hybrid/frozen.sha256)。只有独立复核后才能报告人工标签结果。

### A/B 实测

[逐次原始结果](hybrid/offline.jsonl) · [分组汇总](hybrid/offline.summary.tsv) · [失败与排序明细](hybrid/offline.failures.tsv)

| 集合 | 组 | Recall@5 | Recall@10 | MRR@10 | nDCG@10 | 正确拒绝 | P50 / P95 ms |
| --- | --- | ---: | ---: | ---: | ---: | ---: | ---: |
| tune 44 | A | .7458 | .7458 | .8000 | .7654 | 4/4 | .807 / 1.255 |
| tune 44 | B | .6017 | .6017 | .7250 | .6429 | 2/4 | .028 / .042 |
| test 32 | A | .2308 | .2308 | .2308 | .2308 | 5/6 | .833 / 1.427 |
| test 32 | B | .4487 | .4487 | .4359 | .4178 | 2/6 | .031 / .048 |
| 全量 76 | A | .5429 | .5429 | .5758 | .5548 | 9/10 | .820 / 1.296 |
| 全量 76 | B | .5414 | .5414 | .6111 | .5542 | 4/10 | .030 / .046 |

| test 类型 | 正例查询 / 空查询 | A Recall@10 | B Recall@10 | A / B 正确拒绝 |
| --- | ---: | ---: | ---: | ---: |
| 精确 | 4 / 0 | 1 | 1 | — |
| 同义 | 5 / 0 | 0 | 0 | — |
| 改写 | 5 / 0 | 0 | 0 | — |
| 故障 | 4 / 0 | 0 | .25 | — |
| 多条件 | 4 / 0 | .50 | .9167 | — |
| 困难负样本 | 4 / 1 | 0 | .75 | 1/1、0/1 |
| 无关 | 0 / 5 | — | — | 4/5、2/5 |

- A 使用应用实际关键词解析、MySQL FULLTEXT ngram、原文核验和排序。32/32 篇至少可被一个标题片段检索到。B 使用原推荐模块的 128 维 HashNgram，预建文档向量，按余弦降序、ID 降序，独立评估下限 0.20，32/32 篇自相似度大于 .99。两组模型 API 调用 0，费用 0 元。B 是字符特征基准，不代表语义能力或整个推荐服务。
- 同一套已发布、有发布时间的静态语料，串行五轮，每轮逐题 A 后 B。共 760 条记录。每题只计一次质量，检查各轮前十结果一致。延迟按成功样本最近秩计算，A 375 个，B 380 个。A 包含数据库往返，B 只在进程内计算。均不含建库、卡片装配、HTTP、Redis 分页，无法推算生产吞吐。
- 1、2 都算正例。Recall 为前 K 命中正例占全部正例比例，MRR 取前十首个正例倒数，nDCG 使用 (2^grade − 1)/log2(rank + 1) 和理想前十归一化。正例查询宏平均。无正例题单独统计成功返回空列表的比例，输入错误不能算拒绝成功。Q75 单字“的”不满足关键词规则，A 每轮均拒绝解析，故扣一次拒绝分，未计成功耗时。此样本中第 6–10 位没有新增正例。
- Q49 “cache avalanche” 与视频 16 没有字面命中，B 返回 13、15、23。Q62 “业务写入成功但事件没有发出去” 的候选正例为 18、28，B 仅命中 20，混淆消费者确认和生产者投递。Q66 正例 18 被 B 排到第三。Q73 做蛋糕的问题被 B 匹配到 Django 路由。应复核标签并校准阈值，不能从这些例子断言全库质量。
- 缺标签或索引覆盖不全会中止评分。C 漏召回可由模型或相似度门槛导致。D 丢掉 A/C 前十已有正例标记 fusion_displacement，两路前十均缺失标记 missed_by_both_routes，正例齐全但折损累计增益下降标记 ordering。诊断只指出排名现象。C/D 暂无真实失败样例。

## 复现和 Mock 验收

在仓库根目录执行，要求 Docker、Go、Python 3。每次生成新的临时目录，脚本打印路径，保留 run.log、JSONL、汇总和失败 TSV。默认离线。离线和 Mock 分支清除收费授权、Key 和账本连接变量。

```bash
bash scripts/eval-hybrid.sh --offline
bash scripts/eval-hybrid.sh --mock-24
# 对复核副本重新评分，输出目录必须没有同名报告
out=$(mktemp -d)
cp docs/benchmarks/hybrid/offline.jsonl "$out/"
python3 scripts/score-hybrid.py "$out/offline.jsonl" /path/to/reviewed.tsv
```

小实验仅用 ID 1–24，查询 Q1、16、22、34–39，全部取自 tune。覆盖 Go、gRPC、Redis 缓存、英文同义词、协程共享计数器、缓存集中过期、远程调用、无效商品编号和风扇转速。只按前 24 列判定。A、B 与 C、D 同一批输入，各一轮。C 截取 D 内部同一次向量检索并独立过滤，计时包括向量请求、精确 Top-K 与过滤。D 计并发两路直至融合完成。C 与 D 时延相关，不能当成独立压测。每个查询要求过滤前向量索引完整覆盖 24 条，发生降级即中止。A 单独测关键词查询，D 还需读取文本计算指纹。

[Mock 原始记录](hybrid/mock-24.jsonl) · [用量标记](hybrid/mock-24-usage.json) · [小集 A/B 汇总](hybrid/mock-24.summary.tsv) · [小集 A/B 失败明细](hybrid/mock-24.failures.tsv)

实测本地 Mock 12 次，3 批文档和 9 个查询，覆盖 24/24。外部请求 0，支出 0 元，Mock 没有真实 Token 计数。9 次 C_mock 在默认 0.45 门槛下全部为空，D_mock 只保留命中的关键词。评分器跳过两组 Mock。另用固定向量分数、真实 MySQL 和 Redis 验证非空重叠与分页。全量离线与小集不能横向比较。

## 真实小实验的费用和开关

尚未授权，未执行。按[阿里云百炼同步向量接口中国内地计价](https://help.aliyun.com/zh/model-studio/text-embedding-synchronous-api/)核算 text-embedding-v4，512 维，单请求至多 10 条，每条至多 8192 Token，同步价每千 Token 0.0005 元。多输入同步请求仍用同步单价。不计赠额、折扣或异步 Batch 价格。启用前复核地域、用价和供应商账单规则。

| 项目 | 请求数 | 按每条上限预留的 Token 总和 | 按公开同步价折算 |
| --- | ---: | ---: | ---: |
| 24 篇文档，3 批各 8 条 | 3 | 196608 | 0.098304 元 |
| 9 个查询，C/D 共用 | 9 | 73728 | 0.036864 元 |
| 合计，未考虑本地拦截 | 12 | 270336 | 0.135168 元 |

上表是所有输入都到模型上限的保守计算，实际短文本用量未知。脚本固定使用 3.2 默认配置，单并发，无应用重试。账本为共享累计上限 32 次、100000 Token、50000 微元（0.05 元）。在空账本中调用次数够，Token 和金额无法保证最坏情况跑完。前一次成功按实耗向上取整到微元再释放差额，未知和结算失败保留全额。每批文档先预留 65536 Token、32768 微元，已有占用超过 34464 Token 或 17232 微元就无法启动该批。每个查询预留 8192 Token、4096 微元。空账本的本地金额上限仍是 0.05 元，已有占用会进一步减少可用额度。未读取任何真实账本或账户余额。

原 33 题加三批文档需要 36 次，全部 76 题即使只查 24 篇也要 79 次，均超出 32 次。新增 8 篇没有授权，脚本不会向模型提交。没有扩容或重置账本。小样本只能检查可行性，无法得出 test 集的 C/D 结论。

1. 仅在明确授权后进入独立短期终端。核对 [3.2 配置和停止步骤](../modules/semantic.md)。安全注入 DASHSCOPE_API_KEY、DASHSCOPE_ENDPOINT 和 GCFEED_BUDGET_DSN。使用密钥管理器或 Bash 的 `read -rs` 后 export，不要把密钥放进命令行、仓库、日志或前端。Endpoint 使用北京工作空间 HTTPS 原生接口。预算 DSN 指向已迁移且持久的共享账本，所有调用方保持同一限额，不用临时测试库做账本。
2. 检查 `SELECT calls,tokens,micro_cny,paused FROM semantic_budget WHERE id=1`。确认额度、暂停状态、计价、24 条文档和 9 条查询后，单次执行 `GCFEED_PAID_EMBEDDING=authorized bash scripts/eval-hybrid.sh --paid-24`。该命令可能计费。脚本检查冻结校验和，Go 再核验视频清单和查询清单，按规范化文本计算白名单，逐批核对。不要在常驻 API 或 Worker 打开这次授权。
3. 停止时按 Ctrl+C，按 3.2 说明将共享账本 paused 置 1 阻止新预留（会影响其他实例），撤销临时环境及密钥。已发送请求仍可能计费。复跑会再次提交文档，先核对请求 ID、账本和实际账单。成功试验的 usage JSON 记录已知用量和估算费用，失败记录查 run.log 和账本。不要把本地估算填作实付金额。

## 工程结果

| 检查 | 结果 |
| --- | --- |
| 隔离实例下 `go test -count=1 -p 1 ./...`、`go test -race -count=1 -p 1 ./...` | 各通过 104 个顶层用例，均仅跳过 TestSearchBrowser，已单独运行 |
| `go vet ./...`、`go vet -tags 'semantic_smoke hybrid_eval' ./test` | 均通过 |
| 额外带标签的 TestSemanticSmoke、TestHybridEvaluation | Mock 下 `-race` 通过 |
| `bash scripts/test-search.sh` | Vite 构建和 7 个顶层测试通过，含 Firefox 的 hybrid、semantic 回退提示、浏览历史、快速切词、错误、分页及播放 |
| `bash scripts/eval-hybrid.sh --offline`、`--mock-24` | 均通过，离线复跑失败明细一致 |
| 拒绝测试 | 关闭授权后付费命令在脚本入口退出，临时副本中缺失标签或覆盖不足均被评分器拒绝 |
| OpenSpec 严格校验、git diff --check | 6 项变更通过，无 diff 空白错误 |

完整 Go 回归可用 `bash scripts/test-outbox.sh` 在临时 MySQL、Redis、RabbitMQ 上复现。包含原关键词、Feed、推荐、异步投递和语义索引测试。没有执行历史 Feed 压测。额外的带标签竞态测试可用下列命令复现。

```bash
GCFEED_HYBRID_OUT=$(mktemp -d) GCFEED_HYBRID_EVAL=mock-24 GCFEED_SEMANTIC_SMOKE=mock \
  bash scripts/test-following.sh -race -p 1 -tags 'semantic_smoke hybrid_eval' -run '^Test(HybridEvaluation|SemanticSmoke)$'
```

- 随机固定种子的 100 对列表对照独立逐 ID 参考实现。另测权重、并列、重复 ID、低分、空集、并发启动、单路超时与失败、双路失败。
- TestHybridSnapshot 验证重叠只出现一次、静态分页集合、跨身份和模式拒绝、模型切换失效、同模型刷新及删除、下线、编辑。TestHybridDegradedSnapshot 验证恢复后旧页不重新调用模型。TestHybridConcurrentBudget 用真实 MySQL 预留和模拟向量分支，12 个并发请求竞争 3 次额度，3 个 hybrid_mock、9 个 keyword + budget，均保留 4 个关键词结果。
- 仍需真实模型校准 0.45 下限和 RRF 参数。两路各取前 50 可能漏掉长尾，过滤不可见内容后不会重新扩大范围。关键词和向量共用 MySQL 最终核验，无法在数据库整体宕机时独立提供结果。更大的混合快照会增加 Redis 内存，应监控额度和首屏降级。费用、真实服务超时分布和真实 C/D 排序收益均未验证。

## 本阶段文件清单

以下相对本阶段开始时的工作树列举。未将旧的未提交修改计入本次成果。

- `apps/api/internal/domain/search/{entity,errors,hybrid,hybrid_test}.go`、`internal/application/search/{service,hybrid,hybrid_test}.go`（后续 API 路径相对 apps/api）。
- `configs/{config,config.docker}.yaml`、`internal/infra/config/{config,entity}.go`、`internal/infra/cache/search.go`、`internal/infra/persistence/search/gorm.go`、`internal/interfaces/http/router/router.go`、`internal/interfaces/http/search/handler.go`。
- `test/{hybrid_eval_test,hybrid_integration_test,semantic_smoke_test}.go`。
- `apps/web/src/{App,Search}.jsx`、`scripts/{search-web.mjs,eval-hybrid.sh,score-hybrid.py}`。
- `docs/{product,uiux,modules/search,benchmarks/hybrid}.md`、`docs/benchmarks/hybrid/` 下的清单、冻结校验和、标签与两套原始记录和报表。
- `openspec/changes/add-hybrid-search/` 下的 proposal、design、tasks 与 specs/hybrid-search/spec.md。
