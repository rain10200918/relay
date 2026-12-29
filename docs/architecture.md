# 映流 Relay 后端分层与运行方式

当前 Go 模块有四个独立可执行服务。每个进程单独建连接池，持久状态通过 PostgreSQL 交接。现有网页、API 和历史文件签名继续使用 `http://127.0.0.1:8810`。浏览器只访问一个地址，无需更改 CORS 或重签已发出的文件链接。

[调度与多 Key 配置](scheduling.md) · [长任务与事件实验](dispatch-results.md)

## 运行拓扑

```text
客户应用、客户控制台、运营后台
         │
         ▼
  api  8810 ── /admin/*、/control/* ──► admin  8812
         │                                  │
         │ /v1/files、/objects/*             │ 目录、采购、对账
         ▼                                  ▼
  transfer  8813  ◄── app_delivery ── PostgreSQL ◄── worker  8814
    │      │                ▲                  │          │
    │      └── 验真后结算 ──┘     Outbox ── RabbitMQ ────┤
    ▼                                                    ├── Redis 查单限流
 咔嚓 Snap S3                                            ▼
                                              星创 HTTP 模拟器 8811
```

`8811` 对应 [testkit/starcreate](../backend/testkit/starcreate/main.go)，仅模拟供应商。它独立保存回执，可以在四个业务进程重启后继续返回原任务状态。供应商模拟器通过签名 GET 访问参考文件。上图为默认联调拓扑，每种服务一个实例。[双副本实验](bench.md)使用 8910 入口、独立的测试库与消息队列。

| 可执行入口 | 连接池上限 | 进程职责 | 依赖与停机影响 |
| --- | ---: | --- | --- |
| [api](../backend/cmd/api/main.go) | 20 | 客户认证、模型、报价、订单、钱包、客户静态站与兼容转发 | 停止后 8810 不可访问，已落库订单保留。其他进程不共享它的内存 |
| [admin](../backend/cmd/admin/main.go) | 6 | 后台、运营鉴权、审计、账单修订、目录校验、路由试算 | 首次同步成功后才监听。短时关闭不影响客户下单。长期关闭会触发目录和健康时间保护 |
| [worker](../backend/cmd/worker/main.go) | 12 | 受理事件投递及消费、派发、查单、异常恢复、采购记账 | 单站处理 3 组派发、3 组查单和 1 组恢复循环。停机时订单可进入持久队列，恢复后按原状态继续 |
| [transfer](../backend/cmd/transfer/main.go) | 10 | 媒体授权、上传、探测、下载、校验、转存和客户结算 | 2 个转存循环，4 个并行验真名额。独占读取 Snap 开发存储配置的职责。停机期间新产物等待转存，不提前扣款 |

所有业务进程均提供 `GET /healthz`，返回 `service`、`mode` 和 `status` 等字段。管理脚本核对进程身份和端口。该接口用于检查进程是否响应，数据库、上游和 S3 的业务可用性另由集成测试确认。

## 代码边界

| 目录 | 规则 |
| --- | --- |
| [cmd](../backend/cmd) 与 [bootstrap](../backend/internal/bootstrap) | 启动入口、依赖组装、资源释放。分别装配独立的服务对象 |
| [router](../backend/internal/router)、[middleware](../backend/internal/middleware)、[web](../backend/internal/web) | Gin 路由、同源代理、认证、统一解析与错误响应。代理目标固定到回环地址 |
| [handler](../backend/internal/handler) | 处理 HTTP、参数与响应转换。不能导入数据库、具体仓储、消息队列或供应商适配器 |
| [service](../backend/internal/service) | 订单、运营、素材用例。依赖接口，负责顺序、报价、验真、权限范围及冲突处理 |
| [domain](../backend/internal/domain) 与 [dto](../backend/internal/dto) | 订单请求、销售计价、进位、媒体规则、调度计划、回执判定、账单校验。纯业务规则不依赖 Gin、数据库驱动或具体渠道 |
| [repository](../backend/internal/repository) | 订单、素材、运营、执行四个仓储。负责 SQL 查询、事务和持久化。强一致约束继续复用 [SQL 事务函数](../backend/db) |
| [provider](../backend/internal/provider) | 声明统一的目录、构造、提交、查单、下载接口。启动时依据渠道记录解析适配器。未注册的适配器拒绝启动 |
| [worker](../backend/internal/worker) | 每类执行器提供单次工作方法，分离调度、轮询、恢复和转存。各执行器只拿到实际需要的接口 |
| [infrastructure](../backend/internal/infrastructure) | PostgreSQL 连接和迁移、Redis 计数与 Lua 限流、RabbitMQ、FFmpeg、S3 |
| [lifecycle](../backend/internal/lifecycle) | 启动监听、串行定时循环、优雅退出。后台循环退出后再关连接池 |

[分层自动检查](../backend/testkit/architecture/boundaries_test.go) 会读取非测试源码的 import。举例来说，Handler 直接依赖 Repository、Service 引入 Gin、Worker 引入具体星创客户端都会导致测试失败。

## 一个订单如何跨进程

1. API 读取销售合同和经服务端验真的输入，计算报价。提交时按租户和幂等键锁定原单，单次事务完成冻结、写任务、登记 Outbox 和入队。已有订单只复核原摘要。
2. Worker 消费 RabbitMQ 唤醒事件，并定时扫描数据库。事务开始前探测模拟器和资料读取通路，避免停机时消费发单许可。参考通路不可用时带素材任务延后，纯文本请求仍可派发。
3. 取票后按账户范围、渠道、版本、健康状态、采购总成本和并发余量选路。预占、原请求号、加密信封、一次性许可在同一事务内提交。网络调用在事务外发出，许可结果不确定时禁止盲目重发。
4. 轮询读取持久化的上游号和模型，执行四个滑动窗口。回执依赖租约和版本判断是否仍有效。成功后写入加密产物链接和转存任务。进程退出时，已收到的上游回执另有最多 4 秒用于落库。
5. Transfer 按租约领取产物，完成下载、解码、写 S3、读回和摘要校验。文件登记、交付完成和客户扣款原子提交。重试不重建上游任务。模拟采购账单独立记录，后续账单修订不能改变客户消费。

## 本地运行与排查

从项目根目录运行 `bash scripts/start.sh`。设置 `SKIP_UI_BUILD=1` 可复用已构建的两套静态站点。启动脚本生成 `.run/bin/{api,admin,worker,transfer,starcreate}`。`transfer -migrate` 是一次性安装和检查命令，完成后退出。管理脚本通过 `.run/manager.sock` 控制自己启动的子进程，日志在 `.run/<服务名>.log`。

```sh
python3 scripts/services.py status
python3 scripts/services.py restart worker
python3 scripts/services.py stop transfer
python3 scripts/services.py start transfer
bash scripts/stop.sh
```

只修改某一服务时，可在 `backend` 内构建，例如 `go build -o ../.run/bin/worker ./cmd/worker`，回到根目录执行 `python3 scripts/services.py restart worker`。默认的本机管理脚本不做生产级故障自愈。管理脚本停机后可以单独运行已构建的可执行文件，工作目录仍为项目根目录。不要同时启动两份模拟器使用相同的回执目录。

## 范围

保留既有接口、13 份 SQL、数据库记录、签名格式和对象前缀。当前仅注册星创本地适配器，未开放真实付费出口。实测涵盖进程故障隔离和并发正确性。生产多租户、跨主机发现、负载均衡、跨主机多副本压测和真实供应商账单验收仍属后续工作。

## 本机部署参数

启动时可通过进程环境指定 `RELAY_LISTEN_PORT` 覆盖单个进程的监听端口。`RELAY_API_PORT`、`RELAY_ADMIN_PORT`、`RELAY_TRANSFER_PORT`、`RELAY_MOCK_PORT` 分别指向共享逻辑入口。同一组实例使用同一套逻辑端口和签名密钥，保证引用文件和下载结果能跨副本访问。仅支持 127.0.0.1 的十进制有效端口。压测环境通过独立的 [负载均衡程序](../backend/testkit/balancer/main.go) 轮询分配请求，未开放真实供应商出口。

## 双副本的并发控制

在 8810 单机联调和 8910 压测环境中，业务服务共用同一套迁移。旧库停写并备份后先通过新版 `transfer -migrate` 完成升级，再启动依赖新函数的 API 和 Worker。启动脚本已按此顺序执行。旧二进制不能直接替代数据库回滚。索引在本机停写窗口创建，大库需单独评估建索引与清理历史队列的耗时。

| 阶段 | 可并发的部分 | 一致性边界 |
| --- | --- | --- |
| 客户受理 | [订单仓储](../backend/internal/repository/order/order.go) 先查询已存在的请求。同租户写请求在每个 API 的仓储实例内排队，等待时可取消，也不持有池连接 | [15](../backend/db/15_admission.sql) 在租户行锁下再次查重。新单报价、冻结、文件引用、Outbox 及公平入队同事务提交。只在 PostgreSQL 明确回滚时重试 |
| 队列 | 终态触发器当场删除排队项。[17](../backend/db/17_fair_progress.sql) 过滤过期与无效项，跳过与撤单冲突的行。某租户所有候选都被锁定时推进游标，保留原有额度 | 组游标更新仍在事务内串行，按租户权重发放和扣减额度。等待有截止时间 |
| 选路及预占 | 智能调度独立管理派单和查单。[动态容量](../backend/internal/domain/scheduling/inflight.go)跟随模型耗时、剩余额度和查单积压变化。普通窗口满时收缩容量，429 冷却期间停止该账号派单。成本、速度、均衡三种策略共用相同的准入条件 | [14](../backend/db/14_dispatch.sql) 对预占和释放统一采用资金池在前、配额桶按 ID 在后的顺序。最终占位、订单许可及账本以 PostgreSQL 为准 |
| 查单 | [Worker](../backend/internal/bootstrap/worker/start.go) 单站各 3 个派发和查单循环。多 Key 按原凭据领取，按账号和模型计算分位数。可选[事件流](../backend/internal/bootstrap/worker/events.go)提前唤醒查单，断流回退轮询，重复通知由[数据库](../backend/db/21_events.sql)去重 | [Lua](../backend/db/poll_budget.lua) 预检不消耗额度。实际查单仍须通过账户、Key 分钟、Key 秒、任务四个窗口的原子检查 |
| 交付 | [Transfer](../backend/internal/worker/transfer/worker.go) 在 DB 事务外做解码和对象校验。租约 10 秒，每 3 秒续租，单次续租上限 2 秒 | [转存仓储](../backend/internal/repository/asset/delivery.go) 校验尝试次数、有效租期和完成标志。交付证据、产物及结算原子提交，旧副本不能复活过期租约 |
| 读取 | UUID 等值检索订单。运营概览只合并同批等待中的查询，无跨批缓存 | [16](../backend/db/16_queue_indexes.sql) 为未结束的转存、未发布受理事件、活跃尝试和最近完成列表建索引 |

### 故障处理

- [恢复扫描](../backend/internal/repository/execution/recovery.go) 每次按时间和 ID 前进。派发恢复、超时结单及补排各自每轮最多 50 单，每单单独提交，先锁任务并跳过已锁行。未消费的过期许可可安全撤销。
- 许可已消费且 35 秒后仍无回执的提交进入查证流程。在拿不到上游任务号时，恢复事务同时登记 `no_provider_id` 工单。旧版本遗留的无号任务也会补登记。平台保留预占，不自动重发。原渠道未查明时需要人工核证，客户交付期限届满只解除客户冻结。
- 已经终结的客户订单可能仍有迟到的上游结果。恢复器在独立事务中每次最多关闭 50 个失效转存项，跳过仍持锁的行，标记 `order_closed`。等到有可信上游证据再处理采购金额。
- 金额用整数微元。重放要求当前客户身份合法、请求仍可解析且合同请求摘要相同。平台产品下架或规格收窄后，历史 POST 可能在预校验阶段被拒绝，仍可用任务 ID 查询原单。

参见[压测复现](bench.md)与[性能和对账报告](performance.md)。


## 9010 多租户与多站实验

四个角色仍各运行两个副本，选择实验模式时才加载多租户和多站绑定。身份信息和独立测试密钥由压测管理脚本生成，不改变默认单站迁移。参见[运行与限制](multi-lab.md)和[故障实测](multi.md)。

- API 和 Transfer 按 Bearer 摘要选定租户，重新核验客户授权。任务与产物从所属租户的仓储读写。
- Admin 在各站自己的 scope 内校验并刷新目录，按路由健康、型号闸门的顺序取锁。不同站同名型号可以拥有不同价格，单站的展示目录不会覆盖各站合同。
- Worker 从统一公平队列取任务，按策略比较合格凭据的成本和耗时。资格检查与最终占位分离。每个派发许可绑定固定渠道账号，查单和转存仍使用原绑定。
- 每个模拟站有独立进程、目录和持久任务快照，可配置多把 Key。[账号和钱包](../backend/db/20_credentials.sql)支持共享资金池和独立余额。站点暂停接单和进程中断均可单独验证。跨站切换仅针对尚未发出的任务。
