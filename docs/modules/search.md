# 站内视频搜索

从顶栏或 `/search?q=Redis` 进入。只检索平台视频标题和描述，支持中英文关键词。作者信息用于展示和跳转。默认使用关键词模式。可选的 [3.2 语义模式](semantic.md) 同样只读取标题和描述，不检索字幕或过滤推荐曝光。

## HTTP 契约

[可运行的分页示例与降级处理](../api.md#search) · [OpenAPI](../openapi.yaml)。`mode` 支持 `keyword`、`semantic` 和 `hybrid`，默认 `keyword`。翻页保持原始请求模式，展示使用 `actual_mode`。

`GET /api/search/videos?q=redis&limit=20`，下一页附带 `cursor`，沿用同一查询和身份。示例使用 URL 编码，尤其注意 C++ 和 C#。

```bash
jar=$(mktemp)
curl -sS -c "$jar" -G http://127.0.0.1:8080/api/search/videos \
  --data-urlencode 'q=C++' --data-urlencode 'limit=12'
# 访客下一页使用 -b "$jar" 和同一 q，附带 --data-urlencode "cursor=$cursor"
```

- 输入 2 到 64 个 Unicode 字符。关键词分支最多 8 词。英文数字串可带 ++ 或 # 后缀，连续汉字按短语，混排分开，其他标点作分隔符。每词至少 2 个字符。多词全部匹配。每页 1 到 50 条，默认 20，Web 使用 12。
- 可选 Bearer JWT。凭证无效返回 401。未提供凭证时颁发 128 位随机 HttpOnly、SameSite=Lax 访客 Cookie，有效期一天，仅发往 /api/search，HTTPS 使用 Secure。响应禁止共享缓存。
- 返回 `items`、`has_more`、`next_cursor`、`truncated`、`paging_unavailable`。每项含 video_id、author_id、author_nickname、author_avatar_url、title、description、media_url、cover_url、published_at 和赞、评论、收藏数。返回详情仍以公开 GET /api/videos/:videoId 为准。
- 参数错误、签名不符或跨查询、跨身份返回 400。快照消失返回 410。后续页读 Redis 失败返回 503。两者均需重新搜索。首屏存储失败或达到额度时返回真实结果，若本来有下一页则标记 paging_unavailable，不签发游标。无结果返回空数组。

## 关键词数据与流程

```mermaid
sequenceDiagram
  participant W as Web
  participant S as Search
  participant V as Video API
  participant M as MySQL
  participant R as Redis
  W->>S: GET q + limit + 可选 cursor
  alt 首次
    S->>M: ngram MATCH + 原文核验 + 排序 LIMIT 201
    M-->>S: 有序 Hit
  else 后续
    S->>S: 校验身份、查询与签名
    S->>R: 取快照
    R-->>S: 候选 ID
  end
  S->>M: 按 ID 批量复核状态并取作者、计数
  opt 首次且存在后页
    S->>R: 限额内保存 300 秒
  end
  S-->>W: 卡片、游标或降级标识
  W->>V: GET 视频详情
  V->>M: 按 ID 校验发布状态
  V-->>W: 详情或 404
```

`migration.AutoMigrate` 调用 `infrasearch.EnsureIndex`，在 video 上原子增加 STORED 生成列 search_text_v1 和 ft_search_v1。生成列按标题、空格、描述拼接并转小写。默认二元停用词会影响英文，符号也会被分词器忽略。索引和查询共用同一替换表，将 a/i/e/o/y/+/井号映射为 0/1/3/4/5/6/7。布尔模式逐词要求短语命中，再对原文做带边界的转义正则或中文子串校验，排除数字碰撞和 Django 等误命中。Go 与 Golang 共享别名。SQL 参数绑定，用户不能指定正则、布尔操作符或排序列。无全表 LIKE 兜底。

排序按 MATCH 分数、published_at、id 依次降序。取第 201 条只判断截断。只存前 200 个 ID 与截断标志。复用 BatchGetFeedCards 的发布态、非空发布时间和 account 关联，以及 BatchGetFeedStats。按原顺序跳过失效项并向后补齐，多看一条可见项判断是否还有下一页。游标指向尚未消费的项。快照保留排名，标题编辑不会改变既有排序，重新搜索使用新索引。

Redis 独立短超时客户端。键 `search:session:v1:<随机会话>`。Lua 在固定 300 秒窗口内限制每身份 32 次、全局 10000 次新建，跨窗口至多两代重叠。额度只约束快照，不能充当公共搜索限流。游标十六进制编码会话、偏移及 HMAC-SHA256，签名覆盖版本、登录 UID 或访客标识、去首尾空白的小写查询。多副本须配置相同私有 JWT Secret。样例密钥下另用临时游标签名密钥，重启会使游标失效。

## 迁移与回归

1. 内部客户端先设置私有 `internal.token` 和 `X-Internal-Token`。配置真实 JWT Secret。不要对外发布带示例凭证的服务。
2. 检查 MySQL ngram 插件、词长 2 和停用词设置。先备份并预留表重建的时间、磁盘和写入窗口。先启动单个迁移实例，检查 `SHOW CREATE TABLE video` 与 [实测 DDL](../benchmarks/search/plans.txt)，再更新其余 API、Worker 和 Web。若解析器或索引不符，启动会报错。回退旧应用可保留新增列和索引，旧应用的内部端点需保持网络隔离。
3. [运行隔离测试并核对质量](../benchmarks/search.md)。Feed 读路径、Outbox 和 Worker 消息不参与此次查询。

3.2 通过 SearchMode 接入独立语义索引。浏览器和 HTTP 使用 `mode=semantic` 选择，省略或传 keyword 沿用关键词召回。详见[语义索引](semantic.md)。

## 3.3 混合检索

`GET /api/search/videos?q=Redis&mode=hybrid` 使用原有身份和分页契约。仅首屏并发执行关键词和语义检索。响应包含 requested_mode、actual_mode、fallback_reason、model_version、index_version。未使用向量时版本字段为空。两路成功时返回 hybrid 或 hybrid_mock，即使其中一路没有候选。Mock 没有语义能力。

| hybrid 配置 | 默认值 | 含义 |
| --- | --- | --- |
| keyword_k / semantic_k | 50 / 50 | 每路取 1 至 200 个候选，合并后仍至多 200 条 |
| keyword_timeout / semantic_timeout | 300ms / 3s | 独立截止时间，继承请求取消和更早的截止时间 |
| keyword_weight / semantic_weight | 1 / 1 | 贡献权重，范围 (0, 100] |
| rrf_constant | 60 | 常数，1 至 10000 |
| min_cosine | 0.45 | 余弦下限，0 至 1，待真实模型校准 |

关键词保持原来的全文匹配与原文核验。混合检索先移除低于下限的向量候选，再按每路首次出现的名次求和，贡献为 `weight / (rrf_constant + rank)`，首位为 1，缺席为 0。按总分、视频 ID 降序排列。真实 semantic 单路也使用该下限。原来单独的 Mock 检索仍可查看原始近邻。

语义禁用、未就绪、超时或预算拒绝时，返回 keyword 并写明原因。关键词超时、错误或无法解析时，若向量可用则返回 semantic 或 mock 和对应原因。支持的查询两路均失败返回 503，关键词格式不支持且语义不可用返回 400。业务查询仍需 MySQL 复核卡片和版本，数据库整体故障时无法保证可用。

`semantic` 和 `hybrid` 的签名范围含模式和去首尾空白的原始文本。混合快照额外保存关键词命中时标题与描述的 SHA-256 以及语义命中的内容修订号。翻页逐批检查当前可见性和对应证据，两路重叠需同时通过。模型变化使含向量的旧快照失效，索引普通刷新保持原排名和版本号。降级后即使服务恢复，旧页也不重新计算。沿用 v1 会话和额度，单次读取上限为 32 KiB。先升级全部 API 再发布 Web 切换入口，回滚时顺序相反，无新增迁移。

评估与费用边界见[3.3 验收报告](../benchmarks/hybrid.md)。
