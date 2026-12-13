# 视频 Feed 系统架构图（MVP）

本文按 `mermaid-diagrams` skill 重构：每张图只表达一个概念，节点保持克制，连接线带语义标签，图前给出用途说明。当前实现以 Go API 单体承载账户、视频、Feed 与上传能力，后续能力以演进图呈现。

## 1. 系统上下文

这张图展示 GCFeed 与客户端、存储和演进型基础设施的边界。

```mermaid
---
config:
  theme: base
  layout: dagre
  themeVariables:
    background: transparent
    fontFamily: Inter, PingFang SC, Microsoft YaHei, Arial
    primaryTextColor: "#0F172A"
    lineColor: "#94A3B8"
    clusterBkg: "#F8FAFC"
    clusterBorder: "#CBD5E1"
---
flowchart LR
  %% GCFeed MVP system context
  classDef client fill:#EFF6FF,stroke:#60A5FA,color:#0F172A,stroke-width:1px;
  classDef system fill:#DCFCE7,stroke:#22C55E,color:#0F172A,stroke-width:1px;
  classDef store fill:#F1F5F9,stroke:#64748B,color:#0F172A,stroke-width:1px;
  classDef future fill:#FAE8FF,stroke:#C084FC,color:#0F172A,stroke-width:1px,stroke-dasharray:5 5;

  Web["Web App<br/>React + Vite"]
  Client["移动端 / API 调用方"]
  API["GCFeed API<br/>Go + Gin"]
  MySQL[("MySQL<br/>业务数据")]
  Uploads[("uploads<br/>视频 / 封面 / 头像")]
  Redis[("Redis<br/>缓存与计数")]
  MQ[("RabbitMQ<br/>异步事件")]
  Worker["Worker<br/>Relay 与消费者"]
  ObjectStorage[("对象存储<br/>媒体文件")]

  Web -->|"调用管理与浏览接口"| API
  Client -->|"调用公开 API"| API
  API -->|"读写 account / video / video_stat"| MySQL
  API -->|"保存和读取本地文件"| Uploads
  API -.->|"缓存 Feed 与计数"| Redis
  API -.->|"互动和曝光事件"| MQ
  MySQL -->|"视频发布投递记录"| Worker
  Worker -->|"分别投递两个目标"| MQ
  MQ -->|"消费事件"| Worker
  API -.->|"迁移媒体文件"| ObjectStorage

  class Web,Client client;
  class API,Worker system;
  class MySQL,Uploads,Redis,MQ store;
  class ObjectStorage future;
  linkStyle default stroke:#94A3B8,stroke-width:1.4px
```

## 2. API 内部分层

这张图展示 Go API 单体内部的主要代码层次和依赖方向。

```mermaid
---
config:
  theme: base
  layout: dagre
  themeVariables:
    background: transparent
    fontFamily: Inter, PingFang SC, Microsoft YaHei, Arial
    primaryTextColor: "#0F172A"
    lineColor: "#94A3B8"
    clusterBkg: "#F8FAFC"
    clusterBorder: "#CBD5E1"
---
flowchart LR
  %% Internal layering in apps/api
  classDef entry fill:#F8FAFC,stroke:#94A3B8,color:#0F172A,stroke-width:1px;
  classDef http fill:#DBEAFE,stroke:#3B82F6,color:#0F172A,stroke-width:1px;
  classDef service fill:#DCFCE7,stroke:#22C55E,color:#0F172A,stroke-width:1px;
  classDef domain fill:#CCFBF1,stroke:#14B8A6,color:#0F172A,stroke-width:1px;
  classDef infra fill:#FFEDD5,stroke:#F97316,color:#0F172A,stroke-width:1px;
  classDef store fill:#F1F5F9,stroke:#64748B,color:#0F172A,stroke-width:1px;

  Entry["cmd/feed/main.go<br/>启动装配"]
  Router["Router<br/>路由注册"]
  Auth["JWT Middleware<br/>鉴权上下文"]
  Handlers["HTTP Handlers<br/>account / video / feed / upload"]
  Services["Application Services<br/>account / video / feed"]
  Domains["Domain Models<br/>account / video / feed"]
  Config["Config Loader<br/>configs/config.yaml"]
  JWT["JWT Manager<br/>签发访问令牌"]
  Repo["GORM Repository<br/>仓储实现"]
  SQL["database/sql<br/>MySQL 连接"]
  MySQL[("MySQL")]
  Uploads[("uploads 目录")]

  Entry -->|"加载配置"| Config
  Entry -->|"创建数据库连接"| SQL
  Entry -->|"注册 HTTP 路由"| Router
  Router -->|"校验受保护接口"| Auth
  Auth -->|"解析和签名 Token"| JWT
  Router -->|"分发业务请求"| Handlers
  Handlers -->|"调用用例服务"| Services
  Services -->|"执行领域规则"| Domains
  Services -->|"读写仓储"| Repo
  Repo -->|"复用连接池"| SQL
  SQL -->|"持久化数据"| MySQL
  Handlers -->|"保存上传文件"| Uploads
  Router -->|"暴露静态文件"| Uploads

  class Entry entry;
  class Router,Auth,Handlers http;
  class Services service;
  class Domains domain;
  class Config,JWT,Repo,SQL infra;
  class MySQL,Uploads store;
  linkStyle default stroke:#94A3B8,stroke-width:1.4px
```

## 3. 核心请求链路

这张图展示从注册、登录、上传、发布到刷 Feed 的 MVP 主链路。

```mermaid
---
config:
  theme: base
  themeVariables:
    background: transparent
    fontFamily: Inter, PingFang SC, Microsoft YaHei, Arial
    primaryTextColor: "#0F172A"
    actorBkg: "#EFF6FF"
    actorBorder: "#60A5FA"
    actorTextColor: "#0F172A"
    activationBkgColor: "#DCFCE7"
    activationBorderColor: "#22C55E"
    sequenceNumberColor: "#475569"
    lineColor: "#94A3B8"
---
sequenceDiagram
  autonumber
  participant C as Client
  participant R as Gin Router
  participant H as Handler
  participant S as Service
  participant Repo as GORM Repository
  participant DB as MySQL
  participant Redis as Redis
  participant FS as uploads

  C->>R: POST /api/users
  R->>H: Account.Register
  H->>S: 创建账户
  S->>Repo: Save account
  Repo->>DB: INSERT account
  DB-->>Repo: 返回 user id
  Repo-->>S: 返回用户实体
  S-->>H: 返回 profile
  H-->>C: 201 Created

  C->>R: POST /api/sessions
  R->>H: Account.Login
  H->>S: 校验账号密码
  S->>Repo: FindByAccount
  Repo->>DB: SELECT account
  DB-->>Repo: 返回用户记录
  S-->>H: 返回 Bearer JWT
  H-->>C: 返回 access_token

  C->>R: POST /api/uploads
  R->>H: Upload.Create
  H->>FS: 写入 video / cover / avatar
  FS-->>H: 返回文件路径
  H-->>C: 返回 /uploads/{kind}/{filename}

  C->>R: POST /api/videos
  R->>H: Video.Create
  H->>S: CreatePublished
  S->>Repo: 保存视频、计数和两个投递目标
  Repo->>DB: 事务写入 video、video_stat、video_event_outbox
  DB-->>Repo: 提交后返回 video id 和实际发布时间
  Repo-->>S: 返回视频实体
  S-->>H: 返回视频详情
  H-->>C: 201 Created

  C->>R: GET /api/feed-items?scene=timeline&cursor=...&limit=...
  R->>H: Feed.ListFeedItems
  H->>S: GetFeed(scene=timeline)
  S->>Repo: ListTimelinePage
  Repo->>DB: SELECT video_id, published_at
  DB-->>Repo: 返回轻量页
  S->>Redis: MGET video:card / video:stat
  S->>Repo: BatchGetFeedCards / BatchGetFeedStats
  Repo->>DB: 批量回源缺失卡片和计数
  Repo-->>S: 返回缺失数据
  S-->>H: 返回 items + next_cursor + has_more
  H-->>C: 返回 timeline feed items

  C->>R: PUT /api/videos/{videoId}/like
  R->>H: Interaction.Like
  H->>S: SetAction
  S->>Repo: 更新互动和 video_stat
  S->>Redis: ZINCRBY feed:hot:minute:v1:{minute}

  C->>R: GET /api/feed-items?scene=hot&limit=10
  R->>H: Feed.ListFeedItems
  H->>S: GetFeed(scene=hot)
  S->>Redis: ZUNIONSTORE 最近 60 个分钟桶
  S->>Redis: ZREVRANGE 热榜窗口
  S-->>H: 返回一小时热榜 items + cursor
  H-->>C: 返回 hot feed items
```

### 3.1 关注流的推拉分发与查询

`GET /api/feed-items?scene=following` 需要登录。发布服务在保存视频的事务里读回实际落库的 `published_at`，让发布事件和关注回填使用相同精度。普通作者由 Worker 按粉丝 ID 分批推送，大 V 只维护作者自己的发件箱。

```mermaid
flowchart TD
    Worker[发布事件 Worker] -->|粉丝少于 10000| Inbox[Redis 用户 Inbox]
    Worker -->|粉丝至少 10000| Outbox[Redis 作者 Outbox]
    Follow[关注普通作者] -->|回填最近 100 条| Inbox
    Inbox --> Candidates[按发布时间和视频 ID 合并去重]
    Outbox --> Candidates
    Candidates -->|满页提供查询下界| SQL[MySQL 校验关注关系和视频状态]
    Candidates -->|不足或不可用| Full[MySQL 按原游标查页]
    SQL -->|少于 limit + 1| Full
    SQL -->|达到 limit + 1| Page[确定顺序、has_more 和游标]
    Full --> Page
    Page --> Cards[按通过校验的 ID 批量组装卡片与计数]
```

两种 SQL 都要求 `user_follow.status = 1`、`video.status = 2`、`published_at IS NOT NULL`。取关提交后，即使旧 Fanout 或回填把视频重新写进 Inbox，后续查页也会排除它。缓存卡片仅提供展示字段。MySQL 查页失败时返回加载错误。

可见性以最后一次成功的查页语句读取的状态为准。请求之间没有共享数据库快照。静态集合可完整遍历，刷新首页才能看到排在已读游标之前的新内容。[查询边界与迁移](optimization.md#8-关注流分发与有界回源)说明了每页成本与上线步骤。

<a id="video-outbox"></a>

### 3.2 视频发布与可靠投递

`video_event_outbox` 是 MySQL 中的投递记录。上节的作者 Outbox 是 Redis 关注流候选索引。一个视频发布事件共享一份 EventID 和内容快照，在 MySQL 中分别记录 Fanout 与 Embedding 两个目标的进度。创建时沿用作者和非空幂等键的唯一约束。

```mermaid
flowchart LR
    API[视频发布 API] -->|同一事务| DB[(video + video_stat + 两条投递记录)]
    subgraph W[现有 Worker 进程]
        Relay[Outbox Relay]
        Fan[Fanout]
        Emb[Embedding]
    end
    DB -->|短事务领取| Relay
    Relay -->|带租约凭证写回| DB
    Relay -->|按队列名定向发送| Q1[RabbitMQ 发布队列]
    Relay -->|按队列名定向发送| Q2[RabbitMQ 向量队列]
    Q1 --> Fan
    Q2 --> Emb
    Fan -->|固定 member| Redis[(Redis)]
    Emb -->|按视频和模型更新| Vector[(video_embedding)]
```

新 API 只写 MySQL。旧 Topic Exchange 和绑定仍在，兼容滚动升级期间的旧生产者。Relay 通过默认交换机分别投递到配置中的两个队列。一个目标缺失时，另一个目标仍能独立完成。

```mermaid
sequenceDiagram
    participant API as VideoService
    participant DB as MySQL
    participant R as Worker Relay
    participant B as RabbitMQ
    participant C as 对应消费者
    API->>DB: BEGIN，插入 video，回读 published_at
    API->>DB: 插入 video_stat 和两条相同快照，COMMIT
    DB-->>API: 成功后才返回 HTTP 201
    R->>B: 连接，启用 Confirm 并注册通知
    R->>DB: 短事务 SELECT FOR UPDATE SKIP LOCKED
    R->>DB: 写 PROCESSING、租约与尝试次数，COMMIT
    R->>B: Persistent + mandatory，MessageId 为原 EventID
    alt 不可路由
        B-->>R: basic.return 后仍可能收到 basic.ack
        R->>DB: 按目标安排重试或转 DEAD
    else 正确认收且无 Return
        B-->>R: basic.ack
        R->>DB: 凭有效租约更新 SENT
        B->>C: 独立消费，可早于 SENT 写回
        C-->>B: 处理后手动 ACK
    else 写入超时、NACK、确认超时或通道关闭
        R->>DB: 有效租约内安排重试，状态写回失败则等待租约回收
    end
```

每个发布协程独占 TCP 连接和 Channel，同一时刻仅有一条未确认消息。amqp091-go v1.10.0 对写入阶段的 Context 不提供中断保证，写入截止时主动关闭底层连接。该版本先同步投递 Return 通知，再投递 Confirm。发布器在读取匹配的 Confirm 后检查缓冲的 Return，避免两个通知都可读时随机选中 ACK 造成误判。不确定结果的连接直接废弃。

```mermaid
stateDiagram-v2
    [*] --> PENDING: 同事务创建
    PENDING --> PROCESSING: 到期领取，尝试次数加一
    PROCESSING --> SENT: 有效租约，确认成功且无退回
    PROCESSING --> PENDING: 发送失败后退避或租约到期
    PROCESSING --> DEAD: 失败或租约到期且次数耗尽
    DEAD --> PENDING: 人工指定行重放
    SENT --> [*]: 超过保留期后分批清理
```

状态编号按 PENDING、PROCESSING、SENT、DEAD 依次为 0、1、2、3。完成写入要求行 ID、PROCESSING 状态、当前租约 Token 和未过期条件同时成立，时间按 MySQL 时钟判断。未确认或确认后状态丢失可能产生重复消息。SENT 只描述目标队列的接收结果。

消费前查当前视频发布状态。已删除或下线的视频不再触发新处理。Fanout 继续使用确定性 ZSET member，只预热卡片，计数沿用读穿缓存，避免重投覆盖更新的 Redis 计数。Embedding 保留视频与模型的联合主键和 Upsert。详见[故障注入结果和恢复步骤](benchmarks/video-outbox.md)。

### 3.3 站内 AI 对话

```mermaid
flowchart LR
  Web["Web /assistant"] -->|"JWT + POST"| AI["Assistant Service"]
  AI -->|"限流与预算"| R[(Redis)]
  AI -->|"会话归属与版本"| DB[(MySQL)]
  AI -->|"Chat Completions"| DS["DeepSeek"]
  DS -->|"流式内容或受限工具调用"| AI
  AI -->|"search_videos"| S["Search / keyword"]
  AI -->|"get_video 与引用复核"| C["公开卡片查询"]
  S --> DB
  C --> DB
  AI -->|"SSE + 可见视频卡片"| Web
```

[AI 助手](modules/assistant.md)为可选能力。模型只在登录用户主动发送时调用，正常搜索、播放、Feed 和 Worker 不依赖模型。标题及描述是当前问答依据，视频卡片来自数据库。服务端按用户和修订号更新 `ai_conversation`，推理期间不持有数据库事务。

## 4. 数据模型

这张图展示当前 GORM 自动迁移的三张核心表及 Feed 查询依赖。

```mermaid
---
config:
  theme: base
  themeVariables:
    background: transparent
    fontFamily: Inter, PingFang SC, Microsoft YaHei, Arial
    primaryTextColor: "#0F172A"
    lineColor: "#94A3B8"
---
erDiagram
  ACCOUNT ||--o{ VIDEO : "发布视频"
  VIDEO ||--|| VIDEO_STAT : "拥有计数"

  ACCOUNT {
    bigint id PK
    string account UK
    string password
    string nickname
    string avatar_url
    string role
    int status
  }

  VIDEO {
    bigint id PK
    bigint author_id FK
    string title
    string media_url
    string cover_url
    int status
    datetime published_at
    string idempotency_key
  }

  VIDEO_STAT {
    bigint video_id PK
    int like_count
    int comment_count
    int favorite_count
  }
```

## 5. 演进能力地图

这张图展示已落地闭环和后续模块的连接方式，虚线代表规划中的能力边界。

```mermaid
---
config:
  theme: base
  layout: dagre
  themeVariables:
    background: transparent
    fontFamily: Inter, PingFang SC, Microsoft YaHei, Arial
    primaryTextColor: "#0F172A"
    lineColor: "#94A3B8"
    clusterBkg: "#F8FAFC"
    clusterBorder: "#CBD5E1"
---
flowchart TB
  %% Roadmap map from current MVP to planned modules
  classDef current fill:#DCFCE7,stroke:#22C55E,color:#0F172A,stroke-width:1px;
  classDef growth fill:#FAE8FF,stroke:#C084FC,color:#0F172A,stroke-width:1px,stroke-dasharray:5 5;
  classDef platform fill:#FFEDD5,stroke:#F97316,color:#0F172A,stroke-width:1px,stroke-dasharray:5 5;
  classDef data fill:#F1F5F9,stroke:#64748B,color:#0F172A,stroke-width:1px,stroke-dasharray:5 5;

  Account["账户"]
  Video["视频"]
  Feed["Feed"]
  Upload["上传"]
  Recommendation["推荐"]
  Interaction["互动"]
  Review["审核"]
  Message["消息"]
  Admin["后台运营"]
  Governance["系统治理"]
  Observability["监控告警"]
  AsyncStore[("Redis / MQ / 对象存储")]

  Account -->|"扩展关注关系"| Interaction
  Video -->|"进入内容审核"| Review
  Video -->|"承载点赞评论收藏"| Interaction
  Upload -->|"迁移媒体文件"| AsyncStore
  Feed -->|"接入召回排序"| Recommendation
  Recommendation -->|"返回候选内容"| Feed
  Interaction -->|"投递互动事件"| AsyncStore
  AsyncStore -->|"生成站内通知"| Message
  Admin -->|"处理审核任务"| Review
  Governance -->|"保护核心接口"| Feed
  Observability -->|"采集服务指标"| Governance

  class Account,Video,Feed,Upload current;
  class Recommendation,Interaction,Review,Message,Admin growth;
  class Governance,Observability platform;
  class AsyncStore data;
  linkStyle default stroke:#94A3B8,stroke-width:1.4px
```

## 6. 说明

- 当前代码以 Go API 单体承载账户、视频、Feed 与上传能力，内部按接口层、应用层、领域层、基础设施层组织。
- 对外接口统一挂载在 `/api/*`，静态文件通过 `/uploads/*` 访问，健康检查使用 `/health`。
- 数据持久化使用 MySQL，GORM 自动迁移 `account`、`video`、`video_stat`、`user_follow`、`user_relation_stat` 等表。
- Feed 通过 `scene` 分发策略。`timeline` 和 `following` 按 `published_at DESC, id DESC` 排序，`hot` 按最近 60 分钟互动热度排序，并通过 Base64 游标分页。
- 推荐、互动、审核、消息、治理和监控模块作为演进边界保留，后续可从单体内模块逐步扩展为异步事件和独立服务。
