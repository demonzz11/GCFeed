# GCFeed API 联调手册

[注册与登录](#auth) · [发布与重试](#publish) · [关注流](#following) · [搜索](#search) · [AI 助手](#assistant) · [内部接口](#internal)

本文对应 [demonzz11/GCFeed](https://github.com/demonzz11/GCFeed) 二次开发版。原项目与分支说明见 [README](../README.md)。需要查其他接口时，参见[全部路由与规划项](product.md)和[分模块文档](modules/README.md)。[OpenAPI 3.0 文件](openapi.yaml)覆盖本页的核心用户接口，可导入 Apifox 或 Postman。流式响应建议用 `curl -N` 或浏览器 `fetch` 观察。

<a name="auth"></a>

## 1. 注册与登录

按[快速启动](../README.md#快速启动)运行服务。以下示例使用 Bash、curl、jq 和 OpenSSL，在同一终端执行。默认直连本机 API，Web 同源访问可以使用相对路径。请在开发库操作，上传和发布会写入数据。

```bash
BASE=http://127.0.0.1:8080
curl -fsS "$BASE/health"

# 已有账户可跳过注册。使用本地测试密码，避免在命令历史中留下明文。
read -rp '账号 ' ACCOUNT
read -rsp '密码 ' PASSWORD && echo
credentials=$(printf '%s' "$PASSWORD" | jq -Rs --arg account "$ACCOUNT" '{account:$account,password:.}')
unset PASSWORD
printf '%s' "$credentials" | jq '. + {nickname:"本地用户"}' |
  curl -fsS "$BASE/api/users" -H 'Content-Type: application/json' --data-binary @-

TOKEN=$(printf '%s' "$credentials" |
  curl -fsS "$BASE/api/sessions" -H 'Content-Type: application/json' --data-binary @- |
  jq -er '.access_token')
unset credentials
AUTH="Authorization: Bearer $TOKEN"
curl -fsS "$BASE/api/users/me" -H "$AUTH" | jq
```

| 操作 | 成功响应 | 常见异常 |
| --- | --- | --- |
| `POST /api/users` | `201` 用户资料 | 账号重复 `409`，必填字段缺失 `400` |
| `POST /api/sessions` | `200`，含 `access_token`、`token_type`、`expires_in_seconds` | 凭据错误 `401` |
| `DELETE /api/sessions/current` | `204`，客户端随后清除 JWT | 无服务端令牌撤销列表 |

默认收发 JSON。错误详情通常在 `error` 中，部分中间件使用 `message`，优先按 HTTP 状态码分支。`204` 没有响应体。时间为 RFC 3339 字符串，ID 为整数。业务用户身份来自 JWT，客户端无需传 `user_id`。

<a name="publish"></a>

## 2. 上传、幂等发布与异步投递

分别上传本地视频和封面，拿到 `url` 后创建一次发布请求。上传接口接收 `multipart/form-data`，字段为 `file` 和 `kind`。视频支持 MP4、MOV、WebM，最大 512 MiB、10 分钟。图片支持 JPG、JPEG、PNG、WebP，最大 20 MiB。代理还可能限制请求大小。

```bash
media=$(curl -fsS "$BASE/api/uploads" -H "$AUTH" -F kind=video -F file=@demo.mp4 | jq -er .url)
cover=$(curl -fsS "$BASE/api/uploads" -H "$AUTH" -F kind=cover -F file=@cover.jpg | jq -er .url)
key=$(openssl rand -hex 16)
payload=$(jq -n --arg media "$media" --arg cover "$cover" \
  '{title:"Redis 缓存入门",description:"演示缓存失效和回源",media_url:$media,cover_url:$cover}')

# 响应丢失时仅重跑下面的发布请求，保留 key 与 payload
video=$(curl -fsS "$BASE/api/videos" -H "$AUTH" -H "Idempotency-Key: $key" \
  -H 'Content-Type: application/json' --data "$payload")
id=$(printf '%s' "$video" | jq -er .id)
curl -fsS "$BASE/api/videos/$id" | jq
```

- `POST /api/uploads` 成功返回 `201` 及 `url`、`kind`、`filename`、`size`。重复上传会产生新文件。发布要求 `title`、`media_url`、`cover_url` 非空。标题、描述去首尾空白后分别最多 128、512 **字节**。
- `POST /api/videos` 首次成功返回 `201`，同作者同一 `Idempotency-Key` 命中返回 `200` 和已有视频。键可选，最多 128 字节。不同发布使用不同键，服务端不会用新请求体覆盖旧视频。详情主键是 `id`，列表卡片用 `video_id`。
- 成功表示 MySQL 已提交视频、初始计数及两条投递记录。两个目标共享 EventID，各自等待 RabbitMQ 确认和重试。`SENT` 表示投递已确认，消费者可能尚未完成，也可能收到重复消息。无需因索引尚未可见而再次发布。参见[投递时序与租约状态机](architecture.md#32-视频发布与可靠投递)。
- `GET /api/videos/{videoId}` 可匿名读取上线视频，不存在或不可见返回 `404`。`DELETE /api/videos/{videoId}` 仅作者可用，成功 `204`，无权删除 `403`。上传、删除均未使用发布幂等键。

<a name="following"></a>

## 3. 关注流与游标

`GET /api/feed-items` 与 `POST /api/feed-queries` 使用相同分页字段。`scene` 默认为 `timeline`。`timeline`、`hot` 对访客开放，`following`、`recommend` 需要登录。`limit` 默认为 10，非正整数返回 `400`，大于 100 时按 100 处理。

```bash
page=$(curl -fsSG "$BASE/api/feed-items" -H "$AUTH" -d scene=following -d limit=10)
printf '%s' "$page" | jq '{scene,has_more,ids:[.items[].video_id]}'
if cursor=$(printf '%s' "$page" | jq -er 'select(.has_more) | .next_cursor'); then
  curl -fsSG "$BASE/api/feed-items" -H "$AUTH" -d scene=following -d limit=10 \
    --data-urlencode "cursor=$cursor" | jq
fi
```

新账户没有关注作者时，空列表是正常结果。可用另一个账号发布后，通过 `PUT /api/users/me/following/{targetUserId}` 关注该作者。客户端保持场景与身份不变，原样回传 `next_cursor`，不要用本页长度推断结束。卡片含当前用户的 `liked` 和 `favorited`，见[完整响应](modules/feed.md)。

关注流按 `published_at DESC, id DESC` 排序，排除上一页末项，保留同时间且 ID 更小的项。Redis 收件箱与作者时间线仅提供候选，MySQL 校验关注关系、发布状态及区间缺口。缓存被裁剪后仍能继续翻页。Redis 故障时优先有界回源，数据库保护预算耗尽可能返回 `500`。关注流按请求读取当前关系，不冻结整个浏览会话。

<a name="search"></a>

## 4. 搜索、降级与快照分页

`GET /api/search/videos` 可匿名使用。`q` 为 2–64 个 Unicode 字符。关键词分支要求 1–8 个词，每词至少 2 个字符，多个词需全部匹配。`limit` 默认为 20，范围 1–50。使用 `--data-urlencode` 保留 `C++` 和 `C#` 中的特殊字符。

```bash
jar=$(mktemp)
query='Redis'
mode=keyword
search_page() {
  curl -fsSG "$BASE/api/search/videos" -b "$jar" -c "$jar" \
    --data-urlencode "q=$query" -d "mode=$mode" -d limit=5 "$@"
}
result=$(search_page)
printf '%s' "$result" | jq
if cursor=$(printf '%s' "$result" | jq -er 'select(.has_more) | .next_cursor'); then
  search_page --data-urlencode "cursor=$cursor" | jq
fi
rm -f "$jar"
```

| `mode` | 首屏路径 | 如何判断实际结果 |
| --- | --- | --- |
| `keyword`（默认） | MySQL FULLTEXT + ngram，核验原文及术语 | `actual_mode=keyword` |
| `semantic` | 查询向量与同版本内存索引做精确 Top-K | 未启用或失败时可回退到 `keyword` |
| `hybrid` | 并发召回，余弦阈值过滤，按视频 ID 去重并加权 RRF 融合 | 两路成功时为 `hybrid`，单路失败时显示可用路径与原因 |

`requested_mode` 永远表示用户请求。`actual_mode` 为 `mock` 或 `hybrid_mock` 时使用测试向量，不能据此评价真实模型。`fallback_reason` 说明降级原因。`model_version`、`index_version` 标识向量来源，未使用时为空。默认语义关闭。手动开启真实模型后，语义与混合首屏可能产生费用。

- 访客保留 `gcfeed_search` Cookie，登录用户每页传同一用户的 JWT。翻页沿用原 `q` 和 **请求** 模式，即使上一页发生降级。切换查询、身份或模式时丢弃游标。
- 排名快照有效期 300 秒，关键词候选最多 200 条。`truncated` 表示候选截断，`has_more` 表示当前快照还能否翻页。每页重新校验可见性，跳过已失效项。搜索卡片不含 `liked`、`favorited`。
- 首屏有更多结果但快照无法保存时，保留首屏并返回 `paging_unavailable=true`，不签发下一页游标。签名错误或跨身份返回 `400`，无效 JWT 返回 `401`，快照失效返回 `410`。后续页读缓存失败返回 `503`，恢复后从首屏重搜。详见[检索实现与参数](modules/search.md)。

<a name="assistant"></a>

## 5. AI 助手与 SSE

四个接口均需登录。先调用 `GET /api/assistant/threads` 获取 `{threads, available}`。`available` 反映服务配置，不能保证上游可达或额度充足。未配置密钥时仍可读取和清空历史。

**以下生成请求可能产生模型费用。** 仅在自己的服务端设置 `DEEPSEEK_API_KEY`。提示词与必要上下文会发往模型服务，不要提交敏感数据。应用只提供标题和描述，没有字幕。站内搜索工具复用关键词检索，详情工具受视频 ID 范围和可见性限制。

```bash
curl -fsS "$BASE/api/assistant/threads" -H "$AUTH" | jq
curl -sSN "$BASE/api/assistant/chat" -H "$AUTH" -H 'Content-Type: application/json' \
  --data '{"question":"帮我找讲 Redis 缓存的视频，列出每条的主题"}'
```

`POST /api/assistant/chat` 接受一个 JSON 对象，最多 8192 字节，拒绝未知字段。普通提问 `question` 去首尾空白后为 1–1200 个字符。

| 调用 | 请求字段 |
| --- | --- |
| 新会话 | 传 `question`。从详情页发起时可附加真实 `video_id` |
| 追问 | 传 `question`、`thread_id` 和 `revision`，后两者取自上次 `done.id`、`done.revision` |
| 重新生成 | 传 `thread_id`、`revision`、`regenerate: true`。复用最后一问，成功才替换最后一轮 |
| 停止 | 取消正在读取的 HTTP 请求。浏览器使用 `AbortController.abort()`，curl 使用 Ctrl+C |

例如，下面的请求体使用从上一轮 `done` 事件提取的字段生成追问，`jq` 只构造 JSON，不发起模型请求。

```bash
# 将 done 事件中 data: 后的会话 JSON 保存为 thread.json
jq '{thread_id:.id,revision:.revision,question:"其中哪条适合刚入门的人？"}' thread.json
```

成功开流为 `200 text/event-stream`。浏览器需用 `fetch` 发送 POST 和 JWT。按空行分隔事件，跨网络分片保留未读完的数据，逐事件对 `data` 做 JSON 解析。

| `event` | `data` 类型 | 客户端动作 |
| --- | --- | --- |
| `status` | 字符串 | 更新思考或站内查找状态 |
| `delta` | 字符串 | 追加到当轮草稿 |
| `reset` | 空字符串 | 清除本轮草稿，保留已完成对话 |
| `done` | 完整会话对象 | 用服务端历史替换草稿，保存新版本 |
| `error` | 字符串 | 本次生成失败。丢弃未完成草稿，提示重试 |

`done` 和 `GET /api/assistant/threads/{id}` 返回相同形状，含 `id`、`title`、`revision`、`updated_at`、可选 `video_id` 与 `turns`。每轮含 `question`、`answer`、`tokens`，可选 `source_ids`、`cards`。只使用服务端 `cards` 中的 `video_id`、`title`、`author`、`cover_url` 构建视频跳转 `/videos/{video_id}`。不要把模型正文中的链接当作平台来源。

开流前按状态处理 `400` 非法请求、`401` 未登录、`404` 会话不可见、`409` 版本冲突、`429` 限流或预算不足、`503` 生成不可用和 `504` 超时。开流后收到 `error` 或没有 `done` 就断开，不能凭 HTTP 200 判定成功。遇到断流或版本冲突先重读会话，避免盲目重发付费请求。`DELETE /api/assistant/threads/{id}` 仅清空本人的指定会话，成功 `204`。详见[工具、限额及模拟验收](modules/assistant.md)。

<a name="internal"></a>

## 6. 内部接口和服务边界

以下内部路径统一使用 `POST` 和 `/internal/` 前缀。 `recommendation-candidates`、`exposure-decisions`、`exposures`、`messages`、`playback-qos-reports` 仅用于可信服务。API 按 `internal.token` 校验 `X-Internal-Token`。空值和示例值禁用访问，用户 JWT 不能替代内部凭据。Web Nginx 不将该前缀代理给 API，直连 API 端口仍需服务鉴权。

`GET /health` 检查 HTTP 进程响应，`GET /metrics` 提供 Prometheus 指标。生产环境应限制运维入口。Outbox Relay、向量任务及助手工具均在服务内部执行，没有面向客户端的投递、任务或工具执行 API。
