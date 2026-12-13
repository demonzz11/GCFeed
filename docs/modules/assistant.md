# GCFeed 3.4 站内 AI 助手

从侧栏「AI 助手」进入 `/assistant`，或从 `/videos/:videoId` 点「问 AI」。发送需要登录。回车发送，Shift + 回车换行。停止后未完成的内容不加入历史，重新生成成功后替换本轮。清空会删除当前用户的当前会话。助手只读取视频标题和描述。现有视频模型、上传和播放模块中未发现字幕或视频转写数据。不会自动下载视频、提取音轨或生成字幕。

[首页](../benchmarks/assistant/home.png) · [站内视频卡片](../benchmarks/assistant/results.png) · [多轮及代码高亮](../benchmarks/assistant/code.png) · [移动端视频问答](../benchmarks/assistant/mobile.png)

截图来自 Firefox 实际页面，使用隔离数据库的教学视频和本地协议模拟回答。它们只展示界面及工具链路，不代表 DeepSeek 的实际回答质量。

## HTTP 接口

[请求字段、SSE 事件和断流处理](../api.md#assistant) · [OpenAPI](../openapi.yaml)。所有请求需要当前用户的 Bearer JWT。

| 方法 | 路径 | 成功结果 |
| --- | --- | --- |
| POST | `/api/assistant/chat` | SSE，收到 `done` 后使用完整会话和新版 `revision` |
| GET | `/api/assistant/threads` | 本人会话摘要与 `available` |
| GET | `/api/assistant/threads/{id}` | 本人会话及当前可见的历史 |
| DELETE | `/api/assistant/threads/{id}` | 删除本人的单个会话，返回 204 |

## 启动

在现有 GCFeed 环境中使用 MySQL、Redis 和原有登录服务。API 启动时沿用 AutoMigrate 新建 ai_conversation。部署前配置独立的强 JWT 密钥，确认数据库迁移权限。密钥只注入 API 进程，不能写入前端环境、配置文件、日志或 Git。

本机开发在仓库根目录分别运行以下两组命令。

```bash
cd apps/api
read -rs -p 'DeepSeek API key: ' DEEPSEEK_API_KEY
echo
export DEEPSEEK_API_KEY
go run ./cmd/feed
```

```bash
cd apps/web
npm ci
npm run dev
```

访问 http://localhost:5173/assistant 。使用现有账号登录。Compose 可在启动前由密钥管理器注入同名变量，只传给 api 容器。不要在共享日志输出展开的 Compose 配置。移除密钥后重启 API 可关闭新生成，历史仍可读取和删除。密钥缺失时服务不会伪造回答。

在 `apps/api/configs/config.yaml` 或 `config.docker.yaml` 的 assistant 段调整配置。默认 deepseek-flash，也支持 deepseek-v4-pro。按 [DeepSeek 官方入口](https://api-docs.deepseek.com/) 和 [Chat Completions 文档](https://api-docs.deepseek.com/api/create-chat-completion/) 使用原生 HTTPS POST，显式关闭思考模式，只处理公开内容、工具调用与用量。切换模型前核对[当前定价](https://api-docs.deepseek.com/quick_start/pricing/)。

## 数据流

```mermaid
sequenceDiagram
  participant W as React
  participant A as Go Assistant
  participant R as Redis
  participant M as MySQL
  participant D as DeepSeek
  W->>A: POST /api/assistant/chat + JWT
  A->>R: 用户限流
  A->>M: 按用户加载历史并核对视频
  A->>R: 预留一次调用及 Token
  A->>D: 最近上下文 + 受限工具
  opt 模型发出工具调用
    D-->>A: 分片 tool_calls
    A->>M: Search 或公开详情批量校验
    A->>R: 有结果才预留第二次调用
    A->>D: 回传工具结果，关闭工具
  end
  D-->>A: SSE 文本与 usage
  A-->>W: status / reset / delta
  A->>M: 复核来源，按用户和 revision 条件保存
  A-->>W: done，当前会话和真实视频卡片
```

- 所有接口均要求现有 Bearer JWT。GET `/api/assistant/threads` 返回最近 50 段对话及服务配置状态。GET 或 DELETE `/api/assistant/threads/:id` 读取或清空自己的对话。越权返回 404。
- POST `/api/assistant/chat` 接收 question，首次可带 video_id，后续带 thread_id、revision。regenerate 为 true 时取数据库上轮问题。服务端限定 8192 字节请求体和 1200 字问题。每段会话保留最近 20 轮，送模最多 5 轮历史，单条历史回答最多 900 字。标题最多 120 字，描述最多 600 字。聊天记录以明文 JSON 存 MySQL，只存来源 ID，展示时重新加载卡片。未实现定期清理，清空不等同于从数据库备份或供应商系统删除。
- 客户端用 fetch 接收 POST SSE，开始前失败返回 HTTP 状态，开始后用 error 事件结束。服务端按句子和换行检查内容再发送。连接中断、停止、异常结束、生成超时不保存残缺回答。最终的条件写入在取消前已提交时，刷新历史可看到已完成回答。服务端发送 X-Accel-Buffering: no，链路上的其他代理也需支持流式转发。
- 自然语言由模型提炼为关键词。search_videos 走 3.1 的 Search 和 FULLTEXT，单次最多 3 条。get_video 只接受当前绑定视频、上轮返回或用户问题中明确提到的数字 ID。工具只读，最多 3 个调用，合并去重后最多 5 张卡。空结果由服务端明确回答。无额外向量调用，不依赖 3.3.1 实验。
- 模型只收到当前问题、必要历史和受限视频资料，资料以不可信 JSON 传递。工具名及参数在服务端校验，第二次模型请求不再开放工具。只允许服务端将复核后的 ID 链接到视频页。Markdown 不执行原始 HTML，禁用模型生成的图片和链接。过滤越界编号、URL 及常见虚构观看陈述。自由文本仍可能存在错误和语义层面的提示注入，规则无法证明所有自然语言陈述都属实。对话和资料会发送到 DeepSeek，请勿输入敏感信息。
- 复用 MySQL 卡片查询的发布状态和发布时间约束。在模型调用前、保存当轮以及读取历史时复核。引用已下线时隐藏依赖这些来源的历史回答。已展示的流式内容无法撤回，视频播放接口仍独立核验权限。

## 资源限制

每实例最多 4 个生成任务，每用户 60 秒最多 8 次。整轮 55 秒、每次上游调用最多 45 秒，最多 2 次模型请求，不自动重试，单次输出上限 1200 Token。关闭浏览器请求会向上传递取消。Redis 不可用时拒绝新生成，不切换到无预算模式。现有 Feed、搜索和播放服务不调用助手。

Redis 用 UTC 日期键 ai:budget:YYYYMMDD 共享每日 100 次和 200000 Token 的基础额度，保留两天。每次请求原子预留序列化请求字节数加输出上限和 512 余量。已知 usage.total_tokens 按实际结算并累加 used，未报告或失败保留预留。对话的 tokens 只表示已知用量。此策略是估算保护，无法代替服务商硬性金额上限，Redis 数据丢失可能重置配额。生产环境应使用服务商限额并监控账单。高并发、用户限流和额度不足均可返回 429。

## 验收和复现

2026-12-13 [实际测试记录](../benchmarks/assistant/results.txt)。隔离 MySQL 8.4、Redis 7.4、RabbitMQ 3.13 下全量 Go 测试、竞态测试和 vet 通过。Vite 构建、原搜索 Firefox 回归和助手 Firefox 测试通过。覆盖 SSE 分片和断流、工具与参数拒绝、卡片不可见、跨用户访问、并发修订冲突、限流、预算、超时、取消、缺密钥的独立降级、移动端及播放器跳转。首次发现外部字体加载失败和视频详情按钮顺序回归，改用本地字体并恢复作者按钮原顺序，未放宽原搜索断言。OpenSpec 严格校验 7 项通过。

真实 DeepSeek 测试因当前运行环境未配置密钥而跳过。实际对外模型调用 0 次，未产生模型费用。没有真实 Token、延迟或回答质量数据。上线前仍需验证供应商协议、实际工具选择和自由文本可靠性。

```bash
# 安装前端依赖后，在根目录执行。需要 Docker、Firefox、Node、ffmpeg 和中文字体。
bash scripts/test-assistant.sh
bash scripts/test-search.sh
bash scripts/test-outbox.sh
```

第一个脚本清除模型密钥，用本地 SSE 测试服务、隔离 MySQL 和 Redis，生成本地教学片段。输出新截图目录。第三个脚本还使用临时 RabbitMQ 跑完整 Go 测试、竞态检测和 vet。无需运行历史 Feed 压测。

真实验收单独选择运行。先在当前终端安全设置 DEEPSEEK_API_KEY。以下命令可能付费，限两轮、最多四次上游请求，仅使用隔离库的教学视频及固定提问。每次运行创建独立测试配额，重复执行会重新计费。成功时输出真实来源 ID、模型报告的 Token 和回答。不要在普通 CI 中开启。

```bash
GCFEED_DEEPSEEK_SMOKE=authorized bash scripts/test-following.sh -p 1 -v -run '^TestAssistantLive$'
```

未设置 Key 或未授权会跳过 TestAssistantLive，应检查该用例本身的 PASS 标记。单看整体命令退出码不能证明真实对话已通过。
