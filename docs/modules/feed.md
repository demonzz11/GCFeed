# Feed 模块设计

## 1. 模块职责
负责刷视频主链路，输出游标分页结果并记录观看行为。

## 2. 接口设计

| 方法 | 接口路径 | 作用 | 鉴权 | 幂等键 |
| --- | --- | --- | --- | --- |
| GET | `/api/feed-items` | 获取按 scene 排序的视频流 | following、recommend 需登录 | - |
| POST | `/api/feed-queries` | 使用 JSON 查询同一组场景 | following、recommend 需登录 | - |
| POST | `/api/video-view-events` | 上报曝光和观看事件 | 登录 | - |

### 2.1 Feed Items API

用于返回已上线视频，支持时间线、热榜、关注和推荐 Feed。

#### GET `/api/feed-items`

请求参数：

| 参数 | 位置 | 类型 | 必填 | 默认值 | 说明 |
| --- | --- | --- | --- | --- | --- |
| `cursor` | query | string | 否 | - | 上一页返回的游标 |
| `limit` | query | int | 否 | 10 | 返回数量，最大 100 |
| `scene` | query | string | 否 | `timeline` | Feed 场景包括 `timeline`、`hot`、`following`、`recommend` |

响应：

```json
{
  "scene": "timeline",
  "items": [
    {
      "video_id": 1001,
      "author_id": 12,
      "author_nickname": "tester",
      "author_avatar_url": "https://example.com/avatar.png",
      "title": "first video",
      "description": "hello timeline",
      "media_url": "https://example.com/video.mp4",
      "cover_url": "https://example.com/cover.jpg",
      "like_count": 0,
      "comment_count": 0,
      "favorite_count": 0,
      "liked": false,
      "favorited": false,
      "published_at": "2026-05-03T12:00:00Z"
    }
  ],
  "next_cursor": "eyJwdWJsaXNoZWRfYXQiOiIyMDI2LTA1LTAzVDEyOjAwOjAwWiIsInZpZGVvX2lkIjoxMDAxfQ",
  "has_more": true
}
```

排序规则：

`scene=timeline` 和 `scene=following`

| 排序字段 | 方向 | 说明 |
| --- | --- | --- |
| `published_at` | DESC | 发布时间越新越靠前 |
| `id` | DESC | 同一发布时间下按视频ID倒序 |

`scene=hot`：

| 排序字段 | 方向 | 说明 |
| --- | --- | --- |
| `hot_score` | DESC | 最近 60 个分钟桶内的互动热度分 |
| `video_id` | DESC | 同分时按视频 ID 倒序 |

游标内容：

`scene=timeline` 和 `scene=following`

| 字段 | 说明 |
| --- | --- |
| `published_at` | 当前页最后一条视频的发布时间 |
| `video_id` | 当前页最后一条视频ID |

`scene=hot`：

| 字段 | 说明 |
| --- | --- |
| `window_end` | 当前热榜窗口结束分钟 |
| `offset` | 下一页起始排名位置 |

### 2.2 POST `/api/feed-queries`

JSON 请求示例。`context` 为可选的字符串映射，推荐场景读取 `request_id`。响应结构同 GET，用户身份取自 JWT。

```json
{"scene":"recommend","limit":10,"context":{"request_id":"web-demo-1"}}
```

### 2.3 关注流的续页条件

客户端只需[透传游标](../api.md#following)。当前页末项为 `(t, id)` 时，下一页从 `published_at < t OR (published_at = t AND id < 上一页末项ID)` 开始。Redis v2 时间线使用固定宽度时间与完整 ID 做字典序比较，避免浮点精度和 ID 取模冲突。

- 候选满 `limit + 1` 时，以最末候选为包含端点的下界，MySQL 检查区间内仍然关注且可见的视频。有效项不足时去掉下界再查一次。
- 索引缺失、候选不足、作者发件箱超过 32 个或 Redis 不可用时，从同一游标执行有界 MySQL 查询。缓存空结果不能单独决定结束。
- 作者发件箱是 Redis 时间线，与[视频发布的 MySQL 事务 Outbox](video.md#21-发布成功与重试)用途不同。[故障降级报告](../benchmarks/redis-failover.md)记录了连接拒绝、高延迟与恢复时的开销。

## 3. 数据表设计

Feed 依赖已有 `video` 和 `video_stat` 表读取已上线视频与互动计数。曝光上报写入 `video_view_events` 行为流水，并在 `event_type=exposed` 时维护 `exposures` 聚合索引。

`video_view_events`：

| 字段 | 说明 |
| --- | --- |
| `id` | 主键 |
| `user_id` | 上报用户 |
| `video_id` | 视频 ID |
| `scene` | Feed 场景 |
| `request_id` | 一次 Feed 请求标识 |
| `event_type` | `exposed`、`play`、`complete`、`skip` |
| `watch_ms` | 观看时长 |
| `completed` | 是否完播 |
| `created_at` | 事件时间 |

`exposures`：

| 字段 | 说明 |
| --- | --- |
| `user_id` + `video_id` | 唯一曝光事实 |
| `first_exposed_at` | 首次曝光时间 |
| `last_exposed_at` | 最近曝光时间 |
| `exposure_count` | 重复曝光次数 |
| `last_scene` | 最近曝光场景 |

推荐索引：

```sql
CREATE INDEX idx_video_timeline ON video (status, published_at DESC, id DESC);
```

## 4. Timeline 访问优化

`scene=timeline` 启用 Redis 读缓存：

| 缓存项 | TTL |
| --- | --- |
| 首页 | 5 秒 + 抖动 |
| 后续页 | 45 秒 + 抖动 |
| 视频卡片 | 15 分钟 |
| 视频计数 | 15 秒 |

缓存 key：

```text
feed:page:v1:{scene}:limit:{limit}:first
feed:page:v1:{scene}:limit:{limit}:cursor:{cursorHash}
video:card:v1:{video_id}
video:stat:v1:{video_id}
```

页缓存只保存 `video_id` 和排序字段。Feed Service 读取页后使用 Redis MGET 批量读取 `video:card` 和 `video:stat`，缓存缺失时批量回源 MySQL。页缓存未命中时使用 singleflight 合并同 key 回源请求。

## 5. Hot 访问优化

`scene=hot` 使用 Redis ZSET 维护一小时滑动热榜，粒度为 1 分钟。互动写入时按权重写入当前分钟桶：点赞 3 分，收藏 4 分，评论 5 分；取消点赞、取消收藏、删除评论写入对应负分。

缓存 key：

```text
feed:hot:minute:v1:{yyyyMMddHHmm}
feed:hot:window:v1:{windowEndUnix}
```

读取热榜时，Feed Service 合并窗口结束分钟前 60 个分钟桶，移除汇总分小于等于 0 的条目，再按分数倒序读取当前页。分钟桶 TTL 为 2 小时，窗口临时 key TTL 为 2 分钟。

## 6. 关注流验证

`scene=following` 使用当前登录用户的关注关系。客户端应根据 `has_more` 继续翻页。无登录态返回 401，非法游标返回 400。索引和数据库的职责见[关注流架构](../architecture.md#31-关注流的推拉分发与查询)。

从项目根目录运行以下命令。脚本启动独立的 MySQL 8.4 和 Redis 7.4 容器，使用本机随机端口，退出时清理测试容器及其匿名卷。

```bash
./scripts/test-following.sh -race -run 'Following|Fanout|Backfill' -v
```

也可指定专用实例的 `GCFEED_TEST_REDIS_ADDR` 和 `GCFEED_TEST_MYSQL_DSN`，在 `apps/api` 运行 `go test -count=1 ./...`。测试使用 Redis DB 15，并创建、删除独立的临时 MySQL 库。未配置环境变量时，依赖对应实例的用例会跳过。

- `TestFollowingRedisOrder` 逐条翻页，覆盖同时间、同后六位、亚秒顺序、大 ID 和超出双精度安全整数范围的旧分数。
- `TestFollowingRedisMySQLTraversal` 逐页比对两端排序，验证 1512 条静态数据、两个裁剪上限、部分缺失、只有旧索引和错误类型的 key。
- `TestFollowingConcurrentBackfillFanoutUnfollow` 在回填和 Fanout 选中用户后暂停写入，取关提交后再释放，随后验证重新关注、热卡片、删除和下线。发布事件在进程内交给真实 Worker 处理，未经过 RabbitMQ。
