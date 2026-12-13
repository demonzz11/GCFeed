# GCFeed 3.1 站内视频搜索验收

2026-12-12，本机隔离环境。功能验收与检索质量分开记录。**33 条候选标签由 AI 生成，未经人工复核。仅作临时基线，按计划在 3.3 统一复核，不阻塞 3.1 或 3.2。** 无收费调用、语义模型、生产数据写入或历史 Feed 压测。

## 可复现实验

- Linux x86_64，i5-12450H，Go 1.27.5，MySQL 8.4.13，Redis 7.4.12。Web 使用 Node 26.15.0、Vite 5.4.21、Firefox 162.0。容器只绑定回环随机端口，测试在独立临时 schema 内执行。
- [24 条教学短片原稿](search/videos.tsv) 由本次测试自制，每条包含固定 ID、标题和描述。测试脚本用同一原稿渲染 24 个 960×540、5 秒的 WebM 和封面，结束后清理。它们是文字教学测试片，不能代表线上作者视频或真实用户查询分布。检索测试只入库这些元数据，播放另走浏览器测试。分页专项另用同标题同时间记录，未混入评估。
- [33 条候选标签](search/candidates.tsv) 由助手在评分前根据文案拟定，涵盖精确词、中文、英文缩写、符号、多词和无结果。第二列是候选相关 ID 集合，短横线表示无相关内容。HTTP 只发送第一列查询词，检索器不读取标签或样本 ID。没有独立盲测集。
- [原始 HTTP 计时和排序](search/raw.tsv) 与 [真实 DDL、参数化 SQL 和 EXPLAIN ANALYZE](search/plans.txt) 均来自 TestSearchBaseline。真实 Gin 注册路由和本机 HTTP，单客户端串行，匿名，limit=10。预热 33 次后按固定顺序请求 10 轮。计时从发起 GET 到读完响应并关闭，不含客户端解析。无 Nginx、TLS、线上网络或浏览器渲染。每个查询不足 10 条命中，此组不含 Redis 存取快照的耗时。

```bash
# 在仓库根目录。仅复算已有响应，无需启动服务。
python3 scripts/score-search.py

# 新一轮采样使用空目录，拒绝覆盖旧结果。
out=$(mktemp -d)
GCFEED_SEARCH_RESULTS="$out" bash scripts/test-following.sh -p 1 -run '^TestSearchBaseline$'
python3 scripts/score-search.py "$out/raw.tsv"

# 隔离集成、Web 构建和真实 Firefox 播放。需要 Docker、Go、Node、Firefox、
# 带 drawtext 和 libvpx 的 FFmpeg、fontconfig 及中文字体。
bash scripts/test-search.sh

# 全量后端回归，含隔离 RabbitMQ 以执行原有 Outbox 测试。
bash scripts/test-outbox.sh
```

## 关键词基线

| 指标 | 实测值 | 口径 |
| --- | ---: | --- |
| HTTP 成功 | 330/330 | 10 轮每词排序相同，未检出重复 ID |
| P50 | 1.358 ms | 全部计时按最近秩取值 |
| P95 | 2.584 ms | 同上 |
| Recall@10 | 0.972222 | 30 个有相关项的查询，逐查询召回率宏平均 |
| MRR@10 | 1.000000 | 同上，首个相关排名倒数，未命中记 0 |
| nDCG@10 | 0.979284 | 二值相关性，折扣为 1 / log2(rank+1)，按理想排序归一化 |
| 正确空结果 | 3/3 | Kubernetes、量子计算、视频剪辑，单列且不参与正例均值 |

候选标签下有两处漏召回。“Go 并发”返回 1、2，未命中 3 的互斥锁和协程。“MySQL 事务”只返回 14，未命中 13 的 MVCC 和读视图。两条缺少必需的字面词。MRR 高只表明该小样本中首条相关，不能证明语义能力。

人工复核需逐查询审阅全部 24 条标题和描述，根据实际主题独立选择相关 ID，允许无结果。将经确认的完整 TSV 另存，记录确认人、日期与判定规则，保留原候选文件。用 `python3 scripts/score-search.py docs/benchmarks/search/raw.tsv <人工复核文件>` 对相同冻结排名重新计分。未完成人工确认前，不能把这些数值当作 3.2 的人工对照结论。

## 索引和诊断

TestSearchMigration 在一次性库中恢复迁移前结构，插入同一语料，在 title、description 上建立原始 ngram 索引，运行 `MATCH(title,description) AGAINST (? IN NATURAL LANGUAGE MODE)`。再移除测试索引，执行实际增量迁移并复查当前数据和后续更新。ngram 为 ACTIVE，ngram_token_size=2，innodb_ft_enable_stopword=1，utf8mb4_0900_ai_ci。

| 查询 | 原始命中 ID，按 ID 排序 | 修复后 ID，按 API 顺序 |
| --- | --- | --- |
| Go | 1,2,3,4,12 | 1,12,3,2 |
| C++ | 空 | 6,5 |
| C# | 空 | 8,7 |
| AI | 空 | 10,9 |
| gRPC | 1,11,12 | 12,11 |
| MVCC | 13 | 13 |
| Redis | 8,15,16,17,24 | 24,17,16,15 |

索引对标题和描述的生成列做二元分词，先 MATCH 再核验原文，细节见[搜索模块](../modules/search.md)。五份实际计划均使用 ft_search_v1，索引和排序节点各循环一次。Redis、Go、C++、分布式事务、Redis 缓存的索引输出依次为 4、5、2、2、3 行，排序输出为 4、4、2、2、3 行。Go 过滤了 Django。索引输出行数不等同于内部倒排列表总读取量。LIMIT 201 限制候选返回量，不能保证大库热词的扫描和排序成本。

## 权限与可靠性

- 项目 `apps/web/nginx.conf` 只反代 /api/ 和 /uploads/。使用该配置的隔离 Nginx 对三个 /internal/ POST 均返回 405，测试时上游仅占位。该结论只覆盖当前路径配置。Compose 另以 8080:8080 发布 API，Gin 监听所有接口。没有测试公网、防火墙或生产环境。
- 修复前直接对实际 Register 路由使用 httptest 及隔离 MySQL，缺失或错误令牌均可提交 body 中的 user_id=42。/internal/exposures 返回 201，数据库实际出现用户 42 的曝光记录，/internal/exposure-decisions 和 /internal/recommendation-candidates 均返回 200。修复后整个内部路由组复用 X-Internal-Token。缺失和错误令牌均 401 且无曝光写入，测试用私有令牌分别得到 201、200、200。仓库内 Feed 使用服务直调。空值或示例令牌禁用整个内部路由组，包括原来需要鉴权的消息与播放上报接口，部署前须配置私有令牌。
- 搜索参数有词长、词数、页大小和游标长度上限。SQL 注入式输入未扩大结果。JWT 无效、签名被改、异查询、异账号、丢失访客身份、访客转登录均有拒绝测试。快照 300 秒，实测 TTL 后显式过期得到 410。连接拒绝时首屏 200 且无游标，已有游标请求 503。单身份配额耗尽可保留首屏。
- 207 行同时间同标题中含 4 行不可见，前 200 个可见候选以 10 条一页完整遍历。另在首屏后删除 21 行、下线 1 行并插入新视频，下一页按快照顺序补出 171、170、169。已下线和删除的详情均返回 404。
- Firefox 测试覆盖 C++ URL、回车、故意延迟 Redis 查询 800 ms 后切到 MVCC、浏览器前进后退、作者展示、390px 视口、加载更多、空结果、非法输入与失效详情。刷新 /videos/13 后解码 /uploads/13.webm，断言宽度 960、时长 5 秒、播放进度超过 0.7 秒。只抽查了这一条的真实播放。浏览器测试独立给 13 条描述加分页测试词，未用于质量采样。

## 最终运行结果

| 检查 | 结果 |
| --- | --- |
| go test -count=1 -p 1 ./... | 通过，GCFeed/test 包 41.067 s |
| go test -race -count=1 -p 1 ./... | 通过，GCFeed/test 包 39.991 s |
| go vet ./... | 通过 |
| scripts/test-search.sh | TestParse 和 6 个 TestSearch 用例全部通过，含单独启用的 Firefox 测试 |
| npm run build | Vite 构建成功，32 个模块 |
| openspec validate --all --strict | 4 项通过，0 项失败，标签复核移至 3.3 |

完整 Go 脚本未设置浏览器环境变量，TestSearchBrowser 仅在搜索专项脚本中运行。浏览器测试没有在 race 下运行。本次未压测历史 Feed。小语料无法判断生产容量，未验证多副本部署、网络黑洞或大表迁移停写时长。

## 本阶段文件清单

- Go 领域和应用，相对 `apps/api/internal` 有 `domain/search/{entity,errors,repository,search_test}.go`、`application/search/service.go`。
- 存储与装配，相对 `apps/api/internal` 有 `infra/persistence/search/gorm.go`、`infra/persistence/migration/migration.go`、`infra/cache/search.go`、`interfaces/http/search/{dto,handler}.go`、`interfaces/http/router/router.go`。
- 测试与脚本，`apps/api/test/search_{integration,internal,eval,web}_test.go`、`scripts/{test-search.sh,search-web.mjs,score-search.py}`。
- Web，`apps/web/src/{App.jsx,Search.jsx,styles.css}`。
- 文档，`docs/{product,uiux,modules/README,modules/search,benchmarks/search}.md`、`docs/benchmarks/search/{videos.tsv,candidates.tsv,raw.tsv,plans.txt}`、`openspec/changes/add-video-search/{proposal,design,tasks,specs/video-search/spec}.md`。
