# GCFeed

**Go 短视频平台 · 关注流分发、可靠事件投递、混合检索与站内 AI 助手**

[API 联调手册](docs/api.md) · [OpenAPI 3.0](docs/openapi.yaml) · [路由清单](docs/product.md) · [架构与时序图](docs/architecture.md) · [快速启动](#快速启动)

本仓库由 [demonzz11](https://github.com/demonzz11) 在 [LeoninCS/GCFeed](https://github.com/LeoninCS/GCFeed) 的 [`8cf995c`](https://github.com/LeoninCS/GCFeed/commit/8cf995c) 基础上二次开发，保留原作者和提交历史。原项目已具备 Go/Gin 分层后端、React + Vite 客户端、视频发布、四种 Feed、互动、消息、播放优化和监控。本分支沿用 MySQL、Redis、RabbitMQ 与现有 Worker。

## 二次开发亮点

| 从哪个接口开始 | 本分支解决的问题 | 验证与限制 |
| --- | --- | --- |
| [关注流](docs/api.md#following) · `GET /api/feed-items?scene=following` | Redis 字典序与 MySQL 联合游标对齐。索引缺失、裁剪或异步写入滞后时，按区间校验并有界回源。Redis 故障时跳过同一请求内的重复等待 | [分页正确性与成本](docs/benchmarks/following-correctness.md) · [故障降级实测](docs/benchmarks/redis-failover.md) |
| [发布视频](docs/api.md#publish) · `POST /api/videos` | 发布幂等键配合事务 Outbox，将视频、计数和两条投递记录一起提交。Fanout 与 Embedding 独立确认和重试 | [故障注入记录](docs/benchmarks/video-outbox-results.txt) · 允许重复投递 |
| [站内检索](docs/api.md#search) · `GET /api/search/videos` | MySQL ngram 全文检索，可选语义向量及加权 RRF 混合排序。签名游标绑定身份，响应区分请求模式与实际模式 | [检索评估](docs/benchmarks/hybrid.md) · 标签未经人工复核，未验证付费模型效果 |
| [视频问答](docs/api.md#assistant) · `POST /api/assistant/chat` | Go 原生 DeepSeek 客户端、受限站内工具、SSE 流式回答、可点击视频卡片和多轮历史 | [启用与限制](docs/modules/assistant.md) · 依据标题和描述，当前没有字幕 |

**一次故障实测**　在 4 万条视频、8 并发、Redis 拒绝连接的隔离实验中，关注流 `GetFeed` 的 P95 从 503.39 ms 降至 13.70 ms。Redis 正常时 RPS 下降 1.52%。该结果只覆盖这组服务层调用，不代表端到端 HTTP 延迟。

![GCFeed 站内助手返回可点击的视频卡片](docs/benchmarks/assistant/results.png)

*Firefox 实际页面，使用隔离库教学视频和本地模拟的模型回答。[多轮对话](docs/benchmarks/assistant/code.png) · [移动端问答](docs/benchmarks/assistant/mobile.png)*

## 快速启动

默认可以体验 Feed 和关键词搜索。启用生成式问答前请阅读[助手配置与费用保护](docs/modules/assistant.md)，只向后端注入 `DEEPSEEK_API_KEY`。[语义索引与查询](docs/modules/semantic.md) 独立配置，默认关闭。

### Docker Compose

前置依赖：

- Docker
- Docker Compose

启动：

```bash
cd apps
docker compose up --build
```

后台启动：

```bash
cd apps
docker compose up -d --build
```

查看日志：

```bash
cd apps
docker compose logs -f api web
```

停止：

```bash
cd apps
docker compose down
```

**以下命令会删除持久化数据卷。仅在确认不再需要本地数据时执行。**

```bash
cd apps
docker compose down -v
```

服务地址：

| 服务 | 地址 |
| --- | --- |
| Web | `http://127.0.0.1:5173` |
| API 健康检查 | `http://127.0.0.1:8080/health` |
| API 指标 | `http://127.0.0.1:8080/metrics` |
| MySQL | `127.0.0.1:3307` |
| Redis | `127.0.0.1:6379` |
| RabbitMQ 管理台 | `http://127.0.0.1:15672` |
| Prometheus | `http://127.0.0.1:9090` |
| Grafana 面板 | `http://127.0.0.1:3000/d/gcfeed-overview/gcfeed-overview` |

### 本地开发

```bash
./scripts/start.sh
```

默认地址：

| 服务 | 地址 |
| --- | --- |
| Web | `http://127.0.0.1:5173` |
| API | `http://127.0.0.1:8080` |

## 验证与指标

### 自动化测试

后端测试：

```bash
cd apps/api
go test ./...
```

前端生产构建：

```bash
npm --prefix apps/web run build
```

Compose 配置校验：

```bash
cd apps
docker compose config -q
```

### Feed 压测

详细步骤见 [docs/performance-testing.md](docs/performance-testing.md)，包括最新流、热门榜单、推荐流、极限 QPS 和 Grafana 指标解读。

重点查看 `http_reqs` 后面的 `/s`、`http_req_duration p(95)`、`http_req_failed` 和 `feed_success_rate`。

### 监控面板

Docker Compose 会启动 Prometheus 和 Grafana：

```bash
cd apps
docker compose up -d --build
```

Grafana 默认账号密码：

```text
admin / admin
```

内置面板：`GCFeed / GCFeed Overview`

```text
http://127.0.0.1:3000/d/gcfeed-overview/gcfeed-overview
```

面板覆盖 API QPS、5xx 错误率、API P95、Feed P95、Feed 缓存命中率、上传处理耗时和 Worker 成功率。

Prometheus 抓取目标：

- `gcfeed-api`：`api:8080/metrics`
- `gcfeed-worker`：`worker:9091/metrics`

## 文档地图

| 文档 | 用途 |
| --- | --- |
| [docs/api.md](docs/api.md) · [OpenAPI](docs/openapi.yaml) | 核心接口、可执行示例、错误与重试策略 |
| [docs/product.md](docs/product.md) | 产品范围、模块地图、P0/P1 功能清单 |
| [docs/quickread.md](docs/quickread.md) | 新读者代码阅读路线 |
| [docs/architecture.md](docs/architecture.md) | 系统架构、分层、核心链路、数据模型 |
| [docs/engineering.md](docs/engineering.md) | 工程规范、目录规则、API 风格、测试约定 |
| [docs/optimization.md](docs/optimization.md) | Feed 性能和稳定性专题 |
| [docs/performance-testing.md](docs/performance-testing.md) | k6 压测、QPS/P95 解读、Grafana 指标观察 |
| [docs/uiux.md](docs/uiux.md) | Web 客户端 UI/UX 规格 |
| [docs/modules/](docs/modules/README.md) | 各业务模块设计 |
| [openspec/](openspec/) | OpenSpec 项目基线和变更规格 |

## 开发方式

新增功能优先按 OpenSpec 建 change，再按工程规范实现：

```bash
openspec list
openspec validate --all --strict
```

新增后端模块时参考 [docs/engineering.md](docs/engineering.md) 的分层模板和 [docs/modules/README.md](docs/modules/README.md) 的模块规格入口。
