# GCFeed 2.1 视频发布 Transactional Outbox 验收报告

2026-12-12 · 本机隔离验收 · [架构、时序与状态机](../architecture.md#video-outbox) · [OpenSpec](../../openspec/changes/reliable-video-published-events/specs/video-event-delivery/spec.md) · [测试记录摘录](video-outbox-results.txt)

**生产端九项验收通过。** API 成功提交后，一个视频对应两条持久化投递记录。两者共享 EventID、内容快照和数据库实际存储的发布时间。Relay 按目标独立确认、重试和重放。投递允许重复，SENT 只证明目标队列接收。达到上限的失败需要人工处理。

## 复现与范围

在仓库根目录运行 `bash scripts/test-outbox.sh`。需要 Go、Bash 和可用的 Docker。脚本启动回环端口上的临时 MySQL 8.4、Redis 7.4、RabbitMQ 3.13，使用随机凭证和独立数据库，退出时删除本次容器及卷。不要指向共享实例。故障用例会在校验容器标签后执行 `rabbitmqctl stop_app` 和 `start_app`。使用 `-p 1` 防止其他包的网络故障测试与停机操作重叠。

本次使用 Linux amd64、Go 1.27.5、MySQL 8.4.13、RabbitMQ 3.13.7、amqp091-go v1.10.0、Redis 7.4.12。以下计数来自隔离环境中的 Go JSON 测试输出，忽略没有测试文件的包。复现脚本另在一组全新的隔离容器运行普通测试、竞态检测和 vet，退出码为 0。两组容器及卷均已回收。

| 检查 | 结果 |
| --- | --- |
| `go test -count=1 -p 1 -json ./...` | 82 个顶层测试、15 个子测试通过，0 失败，0 用例跳过 |
| `go test -race -count=1 -p 1 -json ./...` | 同上，无竞态报告 |
| `go vet ./...` | 退出码 0，无输出 |
| `openspec validate --all --strict` | 3 项变更通过，0 失败 |

## 真实故障注入

| 场景 | 注入与断言 | 结果 |
| --- | --- | --- |
| 1. 写入失败 | MySQL BEFORE INSERT 触发器拒绝 embedding 目标。video、video_stat、video_event_outbox 行数均为 0 | 通过 |
| 2. 请求幂等 | 20 个协程提交相同作者和键。只有一次 Created，1 个视频、1 行统计、2 行投递。核对两行 ID、载荷、目标与落库时间 | 通过 |
| 3. Broker 离线 | 建立连接后停止 RabbitMQ 应用，确认无法拨号。VideoService 仍可提交。4 次调度失败后两行仍为 PENDING 且尝试次数为 0。恢复后同一 Relay 自动补发，两个队列都读到原 ID | 通过 |
| 4. 领取进程崩溃 | 子进程提交两条领取后直接以 77 退出。250 ms 租约过期后回收两行，第二次领取获得新 Token | 通过 |
| 5. Confirm 后写回失败 | MySQL 触发器拒绝两条 SENT 更新，实际返回错误 1644。移除触发器并回收租约后重投，两个队列分别收到两条持久化消息，ID 未变 | 通过 |
| 6. 并发与旧凭证 | 锁住 8 行中的 1 行，4 个独立领取者各取至多 2 行。其余 7 行只领取一次。过期和已替换的旧 Token 均不能写回成功或失败 | 通过 |
| 7. 单队列缺失 | 仅声明 Fanout 队列。Fanout 一次成功，Embedding 收到 312 NO_ROUTE。另在同一发布连接连续检查 20 次不可路由结果，无一次误判成功 | 通过 |
| 8. 消费幂等 | 从两个真实队列分别取两条同 ID 消息，调用实际 Worker 处理函数并手动 ACK。Redis Inbox 只有一个成员，预置计数未被覆盖，MySQL 同模型向量只有一条。删除视频后重新调用处理函数未重建已清除的结果 | 通过 |
| 9. 持续失败及重放 | 测试上限设为 3，缺失目标进入 DEAD。统计值为 1，清理和普通调度均未删除或重发它。补建队列后只重放失败行，两队列最终各一条原 ID 消息，SENT 不允许人工重放 | 通过 |

**通知顺序和网络超时**　单元测试分别覆盖 Return 与 ACK 同时可读、NACK、错序标签、取消及关闭。真实队列测试验证路由结果。TCP 代理先转发真实 AMQP 握手，再停止读取发送端数据。4 MiB 写入在设置的 150 ms 预算附近中断，普通测试 151.32 ms，竞态测试 150.97 ms，确认预算为 3 s。反向阻断 Broker 回包时，发布器在 250 ms 确认预算后废弃连接，重连重发后从队列取到两条同 ID 消息。

**额外二进制检查**　在另一个临时 schema 和 Redis DB 14 用源码构建的 Worker 运行。通过 VideoService 建立一个视频和两个目标，手动把 Embedding 行设成 DEAD 模拟运维起点。Worker 自动消费 Fanout，Inbox 成员数为 1，指标 `gcfeed_outbox_rows{status="dead"}` 为 1。执行一次 `-replay-outbox` 后，两行均为 SENT，向量表一行。再次执行返回非零。此检查独立于上表第 9 项的真实不可路由故障，不计入 Go 测试数量。

## 改动清单

以下相对路径位于 `apps/api/`。

| 范围 | 文件 |
| --- | --- |
| 事件与事务 | `internal/domain/video/{event,repository}.go`、`internal/application/video/{service,event}.go`、`internal/infra/persistence/video/gorm.go`、`internal/interfaces/http/router/router.go` |
| 投递模型与迁移 | `internal/domain/outbox/delivery.go`、`internal/infra/persistence/outbox/{model,gorm}.go`、`internal/infra/persistence/migration/migration.go` |
| Relay 和消息传输 | `internal/application/outbox/relay.go`、`internal/infra/mq/{video_publisher,rabbitmq}.go`、`cmd/worker/main.go` |
| 消费与指标 | `internal/application/video/fanout_worker.go`、`internal/infra/metrics/outbox.go`。复用原 Embedding Upsert |
| 配置 | `internal/infra/config/{entity,config,outbox}.go`、`configs/config.yaml`、`configs/config.docker.yaml` |
| 测试 | `internal/infra/config/outbox_test.go`、`internal/infra/mq/video_publisher_test.go`、`test/{video_api,following_integration,outbox_integration,outbox_broker}_test.go` |

仓库根目录另含 [复现脚本](../../scripts/test-outbox.sh)、架构文档、OpenSpec、本文和测试记录。关注流并发回归改从同事务 Outbox 读取事件，保留原时间、分页和可见性断言。本次没有改 Feed 读取路径或执行大规模压测。

## 部署和运维

1. 确认 MySQL 8.4、两个不同的队列名和默认交换机投递权限。核对旧 Topic Exchange 上有无额外订阅者。新版只定向投递给两个指定目标。
2. 先用新版 Worker 的 AutoMigrate 增量创建表与索引，检查 `SHOW CREATE TABLE video_event_outbox`。确认两条唯一索引以及待处理、过期回收和清理索引。API 也复用同一迁移入口。
3. 先升级 Worker。首次成功声明拓扑后启动 Relay，检查队列、消费者、指标服务和日志。旧生产者仍能通过原有绑定发送。
4. 再滚动升级 API。新实例只写事务，无旧发送调用。用单个带幂等键的发布请求核对一个 EventID、两个目标、两条 SENT、实际索引及向量。观察积压、DEAD 和确认失败。旧实例写入的历史记录没有自动补发保证。
5. 回退 API 时保留新版 Worker 和 Outbox 表，先处理未完成记录。不要对同一批事件同时开启旧直发或删除投递记录。

默认每轮至多 16 条，4 个独立发布连接按空闲容量分组领取。空轮询 500 ms，租约 30 s，连接、写入、确认各 3 s。重试从 1 s 起指数增加至 5 min，实际延迟在当次上限的 50% 至 100% 之间随机选择。最多 20 次，维护间隔 5 s，SENT 保留 168 h。参数由 `outbox` 配置段覆盖。未启动过的 Worker 在首次连接 Broker 成功前不会执行 Relay 维护，此时直接查 MySQL 判断积压。

监控 `gcfeed_outbox_rows{status}`、`gcfeed_outbox_oldest_pending_seconds`、`gcfeed_outbox_publish_total{target,result}` 和 `gcfeed_outbox_lease_expired_total`。前两项为全库快照，多实例不应相加。DEAD 非零、最老等待时间持续上升或反复出现 state_error 时检查数据库和队列。修复根因后先查询目标行。

```sql
SELECT id, event_id, video_id, target, attempts, last_error, updated_at
FROM video_event_outbox WHERE status = 3 ORDER BY id LIMIT 50;
```

在挂载正确配置的 Worker 目录执行 `./gcfeed-worker -replay-outbox 123`，将示例 123 替换为确认过的 DEAD 行主键。命令只重置这条记录的尝试次数与错误并使其立即可领取，不直接发送，保留原载荷和 EventID。随后核对投递状态与目标业务结果。

## 仍有的边界

- 没有端到端恰好一次承诺。消费者原有 ACK/NACK 错误处理、解码失败丢弃和业务失败立即重新入队仍有风险。未实现消费死信队列或自动核对已消费结果。
- 本次停止的是 RabbitMQ 应用，未模拟磁盘损坏或多节点失效。租约回收使用真实短命子进程。数据库写回故障用真实触发器注入，未模拟数据库提交响应在网络上丢失。
- Fanout 中断后从头遍历当时的关注关系，没有新增断点表。消费开始时检查视频状态，无法封闭检查后并发删除的窗口，也不清理已经存在的索引和向量。原关注流 SQL 可见性校验继续生效。
- 重投可能重复计算向量、刷新缓存 TTL。当前联合唯一键假定每个视频只发布一次。将来支持重新发布或内容编辑时需要定义版本与乱序规则。
- 维护任务分批清理 SENT，长期写入速率超过清理能力时需关注表增长。没有在本次小规模实验中验证容量、生产部署或历史回补。
