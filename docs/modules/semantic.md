# 3.2 语义索引和搜索

[关键词搜索](search.md)仍是默认模式。视频只使用标题和描述。推荐继续固定读取 hash-ngram-v1。语义索引的模型标识为 `provider:model:revision:dimension`，例如 `dashscope:text-embedding-v4:v1:512`。revision 是平台维护的不可变版本。切换权重、文本模板、地域模型或规范化方式时要显式换版本。原生 HTTP 返回中若包含模型标识则校验，若未返回则只能依据请求配置，无法验证供应商内部权重快照。

## 数据流

```mermaid
sequenceDiagram
  participant A as 发布 API
  participant M as MySQL
  participant W as Worker
  participant R as RabbitMQ
  participant P as Provider
  A->>M: 视频、计数、两条 Outbox 同事务
  W->>R: Relay 单独投递 Embedding
  R->>W: 发布事件
  W->>M: 现有 HashNgram upsert
  W->>M: 加锁重读视频，确保当前版本任务
  W->>R: 本地写入成功后 ACK
  W->>M: 执行器短事务领取，提交租约
  W->>M: 真实请求原子预留调用、Token 和费用
  W->>P: Document 请求
  P-->>W: 向量、请求 ID、用量
  W->>M: 已知用量结算，校验所有权后同事务提交向量和 READY
```

两次消费端本地写入各自幂等。第二次失败会触发已有 NACK 重排机制，再次执行 HashNgram 写入。网络推理不在 RabbitMQ 回调或持锁事务里。关闭执行器仍为新发布事件记录任务，不扫描旧 video 表。常规执行器逐任务调用，批量接口和验收脚本支持多输入。

```mermaid
stateDiagram-v2
  [*] --> PENDING
  PENDING --> PROCESSING: SKIP LOCKED 领取
  PROCESSING --> PROCESSING: 租约过期后换令牌
  PROCESSING --> PENDING: 瞬时错误或限流后退避
  PROCESSING --> READY: 同事务保存向量
  PROCESSING --> FAILED: 永久错误或耗尽尝试
  READY --> PENDING: 内容变化
  FAILED --> PENDING: 人工修复或新内容
  PROCESSING --> DELETED: 删除或下线
  READY --> DELETED: 删除或下线
  PENDING --> DELETED: 删除或下线
  FAILED --> DELETED: 删除或下线
```

- 迁移由现有 AutoMigrate 增加 video_index_task 和 semantic_budget。任务主键为 video_id、model_version，按模型、状态、下次时间或租约到期时间建索引。Claim 使用 MySQL NOW(3)，默认租约 30 秒，最多 5 次。瞬时故障和限流按 2 的尝试次数次方秒退避，指数最多 8。认证、欠费、禁用、预算拒绝和无效响应转 FAILED。相同内容重复投递不会重置失败次数。
- 事务先锁 video，再核对状态、文本 SHA-256、内容修订号、令牌、租约。新内容增加修订号。删除和下线与所有相关任务的 DELETED 同事务，清空租约。旧向量可留在 video_embedding，不再进入检索。当前无视频编辑 API。后续编辑路径应在提交后可靠触发 Ensure。绕过服务直接改标题时查询会排除旧结果，刷新发现不一致会降级，需对变更 ID 重新调用 Ensure。
- API 启动及每 15 秒在一致性读中校对当前模型的可见 READY 清单，加载新增或修订变化的向量，每批 64 条。清单扫描是全量的，向量载荷是增量的。删除通过清单差集同步。单个刷新最多 30 秒。刷新失败、空索引或超过容量均明确降级。不会把未建立索引的历史内容当作已覆盖。
- 每份快照上限默认 10000 条，512 维纯向量约 19.53 MiB。另有 map、元数据和 JSON 临时空间。配置限制为最多 100000 条且总维度元素不超过 3200 万。刷新串行，未变向量复用，原子切换，读者可短时保留旧代。并发默认为每进程 2，不能当作跨实例并发上限。
- 对一个模型空间的全部已就绪向量做 L2 归一化、float32 存储、float64 点积累加，按相似度和视频 ID 降序取最优 201 条，沿用 200 条分页上限。每页从 MySQL 重新读取可见卡片及当前任务修订号和内容哈希。快照包含请求模式、实际模式、模型、索引代号与逐项修订号。跨模式游标拒绝，模型变更要求重搜。刷新同一模型不重排旧页，翻页不再调用模型。

## 调用契约与降级

```bash
curl -G http://127.0.0.1:8080/api/search/videos \
  --data-urlencode 'mode=semantic' --data-urlencode 'q=如何避免缓存同时失效' --data-urlencode 'limit=10'
```

前端搜索结果页可切换模式。保留 3.1 鉴权、Cookie、游标和分页字段。新增 requested_mode、actual_mode、fallback_reason、model_version 和 index_version。actual_mode 可为 keyword、semantic、mock。Mock 是确定性测试数据，不能解释为语义相关性。

语义查询接受 2 到 64 字符。语义不可用时回退关键词，保留原因，如 disabled、not_ready、capacity、budget、rate_limit、busy。若自然语言无法按关键词规则拆词则返回空页，不扩展为无条件查询。Redis 故障只影响新快照和翻页，首屏保留实际模式，无法继续已有快照时要求重搜。结果只覆盖已建索引视频，关键词补全和 RRF 不在本阶段。

## 启用和费用保护

默认 `semantic.provider: mock`、`indexing: false`、`search: false`。在 API 和 Worker 共用的配置文件中设定相同模型版本。先迁移数据库，再更新 Worker 和 API，最后更新 Web。旧 Worker 可能消费消息却不建任务，升级期间应先停止旧消费者。开发时打开两个开关并新发布小样本即可验证 Mock。

真实模式采用[阿里云百炼同步文本向量 HTTP 接口](https://help.aliyun.com/zh/model-studio/text-embedding-synchronous-api/)。仅允许北京工作空间 HTTPS 端点，禁用重定向。配置 provider 为 dashscope，model 为 text-embedding-v4，dimension 为 512，endpoint 使用控制台给出的完整地址，格式如下。

```text
https://{WorkspaceId}.cn-beijing.maas.aliyuncs.com/api/v1/services/embeddings/text-embedding/text-embedding
```

1. 仅通过进程环境注入 DASHSCOPE_API_KEY，另需明确设置 GCFEED_PAID_EMBEDDING=authorized。Compose 当前没有自动转发这些变量，须通过私有部署配置分别注入。严禁把密钥放到 Web、YAML、命令历史、日志或 Git。
2. Worker 仅允许 GCFEED_PAID_DOCUMENT_SHA256 中由空白分隔的最多 24 个小写 SHA-256。计算输入为 BuildVideoText 返回的标题与描述。空名单拒绝全部真实文档，未授权任务进入 FAILED。不会把历史压测库自动送入真实服务。API 开启真实查询后，访客也可消耗共享预算，公开启用前应限制外部访问。
3. 请求使用 input.texts 和 parameters 下的 text_type、dimension、output_type=dense。单批 1 至 10 条，单条最多 4096 UTF-8 字节。接口单条上限 8192 Token。请求超时默认 5 秒，无客户端自动重试。调用日志记录版本、类型、请求 ID、输入条数、耗时、错误类别及 Token，不记录正文。模型响应缺失用量时日志中 0 表示未知。
4. 每次真实 HTTP 请求前在同一数据库的 semantic_budget 单行原子预留 1 次、每条 8192 Token 和对应费用。API、Worker、真实试验须共用同一账本和一致的上限。默认累计 32 次、100000 Token、50000 微元（0.05 元），任一不足即拒绝。按每千 Token 的配置价向上取整到微元，示例为 500 微元/千 Token，启用前须核实账户、地域、币种与当前单价。该估算不能代替供应商账单。没有每日自动清零或赠额抵扣。
5. 仅对成功且用量可信的返回退回差额。未知用量、超时、结算失败或崩溃保留全额预留。远端收到请求但本地未落库时重试仍可能重复计费。共享限制依赖同一 MySQL 及一致配置，无法约束其他项目使用相同密钥的开销。
6. 停止领取需关闭 indexing 并重启 Worker。紧急停付可在共享库执行下列暂停语句，已有在途请求仍可能完成。拒绝期间任务可能进入 FAILED。恢复前核对账本、密钥和允许名单，仅对经确认的单条任务手工重放。保留账本，避免重置全局预算。

```sql
INSERT INTO semantic_budget (id,calls,tokens,micro_cny,paused) VALUES (1,0,0,0,1)
ON DUPLICATE KEY UPDATE paused=1;
SELECT * FROM semantic_budget WHERE id=1;
SELECT model_version,status,COUNT(*) FROM video_index_task GROUP BY model_version,status;
-- 以下两条仅在问题解决并重新授权后执行，绑定参数指定单个任务。
UPDATE semantic_budget SET paused=0 WHERE id=1;
UPDATE video_index_task SET status='PENDING', attempts=0, next_retry_at=NULL, last_error=''
WHERE video_id=? AND model_version=? AND status='FAILED';
```

受限测试和剩余风险见[3.2 验收报告](../benchmarks/semantic.md)。
