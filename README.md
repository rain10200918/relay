# 映流 Relay · V3.1 星创与 Pokoo 视频渠道本地联调

此仓库同时包含客户控制台、运营后台、四个独立 Go 服务和星创协议模拟器。当前版本运行在本机。管理端默认读取星创与 Pokoo 的真实公开数据。在[渠道与资源池](admin/README.md#真实渠道只读接入)可添加两家的真实 API Key，只读同步余额、型号、价格及上游提供的可用性。[客户模型广场](http://127.0.0.1:8810/#models)与创作页默认读取真实模型和[平台售价](admin/README.md#模型定价)，按所选分辨率和时长估算费用，支持上传参考素材、编辑草稿。余额、账单、任务和素材均按已登录账户所属租户读取。客户入口关闭生成和联调报价。星创生成出口限定为本机模拟器，默认使用 `127.0.0.1:8811`，无需星创密钥。

[登录与注册](http://127.0.0.1:8810/) · [我的 API Key](http://127.0.0.1:8810/#keys) · [管理端用户管理](http://127.0.0.1:8810/admin/#/users) · [模型状态](http://127.0.0.1:8810/admin/#/models) · [渠道管理](http://127.0.0.1:8810/admin/#/channels) · [模型定价](http://127.0.0.1:8810/admin/#/pricing)

## 账户与权限

更新到 [迁移 34](backend/db/34_manual_admin.sql) 后，后台始终直接显示管理员登录页。服务启动时不创建管理员。请在数据库中自行添加管理员，详见[手动添加管理员](admin/README.md#手动添加管理员)。未登录浏览器无法创建管理员。客户注册入口照常开放。

注册客户会创建独立租户和零余额钱包。历史联调数据不分配给任何新客户。管理端可设置在途订单上限、调整余额、查看流水和吊销密钥。用户可设置 Key 名称、权限、有效期、请求数和累计消费上限。旧 `.env` 的静态令牌不具备门户访问权限。详见[接口和权限说明](docs/http.md)。

## 本轮容量验收与调度校准

[离线交互报告](docs/capacity.html) · [优化前后对照与容量建议](docs/capacity.md) · [策略校准及原始极端样本](docs/calibration.md) · [复算与重跑](docs/capacity-run.md)

本轮分别验证入口、实际交付、进程扩展和两轮 6 小时故障恢复。压测使用独立数据库、Redis、RabbitMQ、模拟钱包和本地文件空间。前一轮数据保留在下方，当前验收口径以本轮报告为准。

## 串行复测与改派优化

[交互报告](docs/serial.html) · [策略、验收与复现](docs/serial.md) · [逐组指标](docs/serial-summary.json)

六组前后对照与一组成本补测按顺序独立启动。默认策略仍为 `cost`，数据库迁移保持 25。新版收紧高价普通单的派发条件，给确认拒单保留快速改派机会，合并同账号 Redis 窗口读取。下方报告与演示为历史版本，运行中的服务需重启才能加载新逻辑。

## 成本优先与长任务调度

[默认策略演示](http://127.0.0.1:12210/) · [调度监控](http://127.0.0.1:12210/admin/#/monitor) · [计费对账](http://127.0.0.1:12210/admin/#/billing) · [长任务压测报告](docs/real.html) · [调度规则与复现](docs/real.md) · [指标 JSON](docs/real-summary.json)

`MULTI_POLICY=costdemo bash scripts/multi_up.sh` 启动双渠道演示。默认策略为 `cost`，显式选择 `MULTI_STRATEGY=speed` 或 `MULTI_STRATEGY=balanced` 可覆盖。现有进程需要重启加载配置，保留显式策略。迁移仍为 25。压测用模拟生成、独立业务库及测试价目。下方保留往期实验入口和历史数据。

## 跨渠道改派与备用容量

[改派版演示](http://127.0.0.1:10910/) · [调度监控](http://127.0.0.1:10910/admin/#/monitor) · [计费对账](http://127.0.0.1:10910/admin/#/billing) · [前后对照与分站结果](docs/guard.html) · [配置、验收和复现](docs/guard.md) · [指标 JSON](docs/guard-summary.json)

本版演示用 `MULTI_POLICY=guarddemo bash scripts/multi_up.sh`。请先按下文完成依赖安装与构建。迁移 24、25 增加改派优先队列与可调整的备用容量。每把 Key 默认最多 3 个预留名额，可按账号在线调整 `provider_scopes.failover_slots`。只有已确认零采购的明确拒单可以换站，未知受理继续查证。实际查单沿用账号和 Key 双层原子限流。旧版压测结果保留在后续章节。

## 统一视频模型与自动选路

[客户工作台](http://127.0.0.1:10510/) · [渠道管理](http://127.0.0.1:10510/admin/#/channels) · [双渠道试算](http://127.0.0.1:10510/admin/#/quote?platform=seedance-2.5&duration=15) · [调度监控](http://127.0.0.1:10510/admin/#/monitor)

[模型、API、迁移和复现](docs/unified.md) · [三组实测对照](docs/unified.html) · [验收汇总](docs/unified-summary.json)

统一模型演示使用 `MULTI_POLICY=unified MULTI_STRATEGY=cost bash scripts/multi_up.sh`。启动前按接入说明构建前后端。视频仅使用 `seedance-2.6`、`seedance-2.5`、`happywan`，统一对客计费。星创按豆、Pokoo 按积分分账。站点选择由服务端决定，真实生成出口关闭。10110 的旧版模拟库升级后使用相同的模型目录。

## 智能调度及多 Key 长任务

[配置和数据库说明](docs/scheduling.md) · [对照实验](docs/dispatch-results.md) · [离线图表](docs/dispatch-results.html)

推荐使用双 Key、成本优先调度和自适应轮询。提供可选的就绪事件接口，当前仅模拟器启用 SSE 扩展。已确认的 429 冷却优先于普通调度与事件。单站旧配置保持兼容。

## 多租户与多站压测

独立实验环境使用 9010 入口、8 个租户和 4 个星创模拟站，每站有独立的 Key、价目、并发上限、轮询预算和持久回执。API 与转存服务按客户 Bearer 分流，Worker 支持成本、速度和均衡策略，旧实验按采购成本选路。多站模式只提供实验 API 和离线报告，保持日常演示环境的单站页面不变。

[持续压测与故障复盘](docs/multi.md) · [四站交互图表](docs/multi.html) · [实验配置和复算](docs/multi-lab.md)

## 双副本压测

本机可并行运行四服务各两个副本，隔离的 PostgreSQL、Redis、RabbitMQ 和星创模拟器使用独立目录及端口。默认联调地址仍为 8810。压测环境使用 [8910](http://127.0.0.1:8910/)，测试凭据单独生成。两套前台使用相同 Cookie 名称，若需同时操作，请分别使用 127.0.0.1 和 localhost 或隔离浏览器配置。

[优化前后对比与核账](docs/performance.md) · [交互式性能报告](docs/performance.html) · [原始基线](docs/bench-results.md) · [启动和复测方法](docs/bench.md)

## 账户回归

在项目根目录按启动说明构建两端后，用本机专用 PostgreSQL 测试集群运行。测试仅访问 `.run/b/.run/pgsocket` 下的 58431 端口，使用随机名称的临时数据库，结束后删除该临时库。浏览器回归需要 Chrome 和可访问的公开模型目录。

```sh
cd backend
RELAY_RETAIL_POSTGRES=1 go test -count=1 -race -run TestPortal ./internal/handler/admin
RELAY_RETAIL_POSTGRES=1 RELAY_RETAIL_BROWSER=1 go test -count=1 -run TestPricingBrowser ./internal/handler/admin
```

下文的性能报告与独立压测环境保留原有实验口径。门户不会因 `?lab=1` 启用生成，历史单租户脚本中的静态密钥也不能用于门户验收。

## 启动和停止

在项目根目录操作。已在 macOS、Go 1.27.5、Node 26、npm 11、PostgreSQL 18、Redis、RabbitMQ 4、FFmpeg 和 Chrome 下验证。`go.mod` 要求 Go 1.26 以上。需有 `ffprobe`、`ffmpeg`、`initdb`、`pg_ctl`、`psql`、`redis-server`、`redis-cli`、`openssl`、Python 3.11 以上 和可用的 Docker 环境。首轮构建会下载依赖和 RabbitMQ 镜像。PostgreSQL、Redis 走本项目的 Unix 套接字，路径过长时请使用较短的工作目录。

```sh
bash scripts/start.sh
```

启动脚本先通过 `transfer -migrate` 校验或初始化数据库，然后由本地管理脚本分别启动进程。星创模拟器是独立的测试依赖。

第二次启动可用 `SKIP_UI_BUILD=1 bash scripts/start.sh` 复用静态包。服务在前台运行，Ctrl+C 或另一个终端执行 `bash scripts/stop.sh` 可停应用。`bash scripts/stop.sh --all` 还会停止此项目的 PostgreSQL、Redis 和默认容器 `relay31-lab-mq`，保留数据。数据库仅监听本机套接字，RabbitMQ 映射到 `127.0.0.1:56831`。健康状态见 [healthz](http://127.0.0.1:8810/healthz)。

首次启动会生成权限为 0600 的 `.env`，包括随机客户密钥、运营密钥和本地加密密钥。`.run/` 保存私有数据库、Redis 和模拟器回执。不要把这两处内容提交、外发、覆盖或与其他实例共用。模拟回执逐单落盘，重启会核对样片摘要。

### 咔嚓 Snap 存储

当前工作区的 `.env` 指向咔嚓 Snap 开发配置。首启时若不存在 `.env` 且本机有 `$HOME/IdeaProjects/kachasnap/config/storage-dev.yaml`，脚本会自动设置文件路径。也可在首次运行前将 `.env.example` 复制为 `.env`，设置以下字段，凭据直接从该 YAML 读取。

```dotenv
SNAP_STORAGE_FILE=/absolute/path/to/kachasnap/config/storage-dev.yaml
S3_BUCKET=seedance
S3_REGION=us-east-1
S3_PREFIX=relay-local
```

- 服务只读配置中的 `STORAGE_LOCAL_ENDPOINT`、`STORAGE_LOCAL_ACCESS_KEY` 和 `STORAGE_LOCAL_SECRET_KEY`。不改 Snap 配置，不扫描旧对象。独立前缀 `relay-local/v1/<UUID>`，不创建桶或改访问策略。仅后端持有凭据。
- 也可显式传入 `S3_ENDPOINT`、`S3_ACCESS_KEY`、`S3_SECRET_KEY`。配置了 Snap 却无法读取时，启动失败。全新环境没有任何存储配置时用 `.run/objects` 本地目录。健康检查的 `storage` 字段应与预期相符。
- 首次建库固定存储端点和桶。请保留原配置及对象前缀，已有数据不要直接切换。访问期限为 7 天，目前未启动物理删除，实测对象会保留在专用前缀中。
- 浏览器用短期签名访问本机对象接口，由后端校验、读写 S3 和比对 SHA-256。单个文件上限 128 MiB，单段参考视频上限 15 秒。大文件分片、外部 URL 抓取和跨网供应商访问另行接入。

## 独立进程

[架构与进程调用关系](docs/architecture.md) · [四服务回归记录](docs/acceptance.md)

| 服务 | 本机端口 | 负责范围 |
| --- | --- | --- |
| api | 8810 | 客户 API、客户网页、同源转发 |
| admin | 8812 | 管理 API、运营网页、目录与价格核对、计费对账 |
| worker | 8814 | 调度、发单、查单、采购凭证、异常恢复。HTTP 仅暴露进程健康检查 |
| transfer | 8813 | 文件登记、签名对象网关、媒体校验、转存和客户交付结算 |

前台和后台仍使用 8810 原地址。以下命令从项目根目录执行，不修改其他服务的数据或配置。

```sh
python3 scripts/services.py status
python3 scripts/services.py restart worker
python3 scripts/services.py stop transfer
python3 scripts/services.py start transfer
```

## 实现结构

| 目录 | 作用 |
| --- | --- |
| [customer](customer/README.md) | Nuxt 4、Vue 3、TypeScript。调试台、混合参考、报价、任务、示例代码、费用明细 |
| [admin](admin/README.md) | Vue 3、Arco、Vite。模型看板、渠道、资源池、监控、异常、订单、路由模拟和对账 |
| [backend](backend) | Go、Gin、pgx、Redis、RabbitMQ、MinIO SDK。API、限额、队列执行与交付 |
| [backend/internal/provider/starcreate](backend/internal/provider/starcreate) | 原生请求、响应判定、查单、产物下载、本地 HTTP 模拟器 |
| [backend/db](backend/db) | V3.1 SQL 01–10、11 本地初始化、12 起增量迁移、价格快照与 Redis 脚本 |
| [backend/dbtests](backend/dbtests) | 独立数据库的计费、并发、供应商协议、素材和轮询测试 |
| [docs/http.md](docs/http.md) | 已开放的 API、请求示例、异常处理与状态 |
| [docs/acceptance.md](docs/acceptance.md) | 本轮实测结果、复测命令和已知边界 |

### 调度和账务

1. 命中幂等键时，`replay_local` 验证权限和请求摘要。其他请求先经过当前租户的写入通道，再由 `admit_local` 锁定租户、重查幂等键并在同一事务中完成受理与入队。`submit_order` 在事务中检查幂等键及规范请求、封存销售合同、绑定参考文件、冻结费用、写任务和 Outbox。相同请求复用订单，参数变化返回 409。首次受理才入队。RabbitMQ 负责唤醒，数据库周期扫描兜底。
2. `pick_fair` 按组游标和租户额度取单。已终结的订单在同一事务内移出队列。调度跳过锁定的候选并推进租户游标。只有本地受理阶段遇到数据库确认回滚的死锁或序列化失败时才有限重试。挑选已核准、未熔断、有名额且不在冷却期的同产品路径，按配置比较采购总成本、预计交付时间或两者的加权分数。
3. `reserve_dispatch` 在一次事务内预留账户和 Key 并发、采购金额和输入版本。绑定上游请求号，把完整请求加密保存，消费一次性发单许可并提交事务，随后才发出 HTTP。响应不确定时不重新创建订单。有任务号则原单查证，无号保留风险记录。
4. Redis Lua 同时检查账户每分钟 120、Key 每分钟 60、Key 每秒 10、同 Key 同任务每 5 秒 1 次的滑动窗口。启用智能调度时，普通查单窗口用尽只暂停查单并收缩新增在途目标。明确的 429 按 Retry-After 暂停该账号派单和查单。Redis 失联时暂停使用受影响的凭据。暂停渠道仍会处理已接订单。
5. 下载到本地临时文件后检查文件签名、流类型、尺寸和时长，执行 FFmpeg 解码，写入独立对象并重新读取比对摘要。Transfer 每 3 秒续租，过期租约禁止交付。落库交付和客户扣款同事务。未交付只释放已冻结金额。上游累计扣豆、退豆和修订账单独立核算，修订不改客户钱包。
6. 每分钟检查模拟目录。已发布型号的 ID、价格或能力改变时，原绑定进入复核，禁止自动追随新价或替换型号。新条目仅展示。运营端可手动刷新目录及暂停或恢复整个渠道。

### 本地示例合同

以下价格仅适用于隔离的本地压测环境。默认客户页的售价由运营人员在模型定价页单独设置，未配置时显示未定价。

联调视频按**请求输出秒数**每秒 ¥0.50，另收每段输入视频向上取整后的 ¥0.10/秒，图片每张 ¥0.20。初始客户余额与采购预算分别 ¥1,000。模拟换算为 100 豆/元。所有金额使用整数微元，豆数使用十进制定点。以下均为本地价格快照。

| 客户型号 | 开放规格 | 星创采购候选 |
| --- | --- | --- |
| seedance-2.6 | 720p，4–30 秒 | SEEDANCE_26_V3 每条 55 豆，SEEDANCE_26_SECONDS 每秒 3.5 豆 |
| seedance-2.5 | 720p，4–30 秒 | SEEDANCE_25_PER_SECOND 无参考视频每秒 3.96 豆，有视频时按输出秒数加每段输入各自进位后的秒数，每秒 2.42 豆 |
| happywan | 720p，4–45 秒 | WAN_HAPPYWAN_45_PRIME 每条 40 豆，WAN_HAPPYWAN_SECONDS 每秒 2 豆 |
| gpt-image-2.6 | 1k，单张 | gpt-image-2.6 每次 1 豆 |

例子中，Seedance 2.6 的 15 秒视频选 52.5 豆的按秒档，16 秒选 55 豆的按条档。Seedance 2.5 的 10 秒视频带 2.1 秒和 3.2 秒两段参考，采购额为 (10 + 3 + 4) × 2.42 = 41.14 豆。实际选择还受渠道开关、目录、资金和可用名额约束。

## 使用边界

当前运行配置只适用于本机，数据库使用本地建库身份，勿对公网开放。真实密钥的账户回包验收、上游账单核销、资产跨网读取、生产级身份与网络配置、客户回调、无号异常的人工处置闭环、对象清理、跨主机生产压测均需另行验收。管理端默认显示上游公示，联调区单独按本地订单统计。未绑定的目录行不能发单。本仓库不包含任何真实星创付费调用开关。默认启动脚本每种服务启动一个实例，双副本请用独立压测脚本。
