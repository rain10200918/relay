# Relay V3.1 · 星创调度、查单与资金隔离

[实验结果](dispatch-results.md) · [离线报告](dispatch-results.html) · [星创公开 API 文档](https://starcreateai.com/developers/)

当前版本默认使用 `cost`，保留显式指定的 `speed` 和 `balanced`。本页记录单站历史实验，双渠道长任务的容量预算和排序规则见[新版本实测](real.md)。

## 运行边界

现有四个 Go 服务仍只连接回环模拟站。开发 S3 可以单独启用。公开文档确认了独立的 client_request_id、按 taskId 查询、终态停止和 429 的 Retry-After。提交不共用生成并发配额、各项查单限额和 10～15 秒的建议间隔，采用本项目给定的星创规则。未对真实上游探测限额。事件流是本地协议扩展，星创适配器默认走轮询。

## 一个账号与多把 Key

一个星创账号对应一个 `provider_scopes`，一个 Key 对应一个 `accounts` 行和一个 `provider_credentials`，前者沿用旧表的采购身份含义。每把 Key 绑定自己的报价版本、模型路由、客户端、查单租约和转存客户端。跨 Key 不复用待查询的 taskId。换 Key 要创建新身份，老身份排空在途任务后才能下线。站点目录按 scope 共用。

推荐每账号两把 Key。分钟上限为 `min(120, 60 × 可用 Key 数)`，两把已覆盖账号上限。增加 Key 可用于隔离故障，无法把同账号额度扩到 180 次/分钟。

| 约束 | 实现 |
|---|---|
| 租户重试 | 租户内幂等键去重，参数摘要冻结。提交许可和 client_request_id 与一次尝试绑定 |
| 共享余额 | `shared` 的采购账户指向同一个 funding_pool，汇总资金时每池只计一次 |
| 独立余额 | `dedicated` 新建专属池，禁止与其他 Key 共用。共享账号限流继续生效 |
| 可用采购预算 | 按该 Key 的实际资金池比较限额、在途冻结、累计已花、安全余量。余额不足的路由被过滤 |
| 客户账 | 受理冻结，成功交付结算，明确失败释放。客户销售合同与选择哪一把 Key 独立 |
| 超时、202、429 | 未确认的创建保留原始凭据和请求身份，有 ID 则按原绑定查单，无 ID 进入待核实。不会因为超时换 Key 重发 |

增量 18～21 依次引入就绪队列顺序和双 Worker 轮转、模型历史与分 Key 查单、账号容量与钱包、事件标记。旧迁移的摘要不变。新库执行 `transfer -migrate`，已有库同命令增量升级。只在本地模型目录与模拟账户上测试。

以下 SQL 通过已批准模板复制当前报价和已发布绑定，引用使用别名，明文 Key 留在业务密钥配置中。相同引用和参数重复执行返回原 credential ID。新增 Key 后在站点私有配置 `extra` 追加对应的 `alias`、`key`、`wallet`，同步模拟站授权，将配置分发给 Worker 和 Transfer 后重启实例。仅写 SQL 不会创建可用的 HTTP 客户端。

```sql
-- 使用 psql 的 scope_id 变量传入已存在的星创账号 UUID
SELECT relay.add_starcreate_key(:'scope_id','K-01-02',
  'mock://isolated/STC-01/K-01-02',96,'shared');
-- 独立余额示例，100000000 微元 = 100 元
SELECT relay.add_starcreate_key(:'scope_id','K-01-03',
  'mock://isolated/STC-01/K-01-03',96,'dedicated',100000000);
SELECT relay.set_scope_capacity(:'scope_id',48);
```

`set_scope_capacity` 可在线调整账号保护线。设为 0 只停新增派单。目标低于当前占用时，`drain_target` 记录目标，现有任务逐单释放并发位，允许原凭证继续查询和交付。再提额受每把 Key 已配置的独立保护线约束。管理端 `GET /control/lab` 使用管理 Bearer，返回每 Key 别名、钱包类型、池标识、占用、到期量、冷却截止与账号占用。同名池的 held_mu 与 spent_mu 不应求和。

## 调度和过载保护

1. API 接受任务后，租户按配额进入公平队列。就绪任务在同一租户内按原始创建时间排序，以到期时间、入队时间和 ID 破同分。退避不改变创建时间。取消锁被跳过，公平游标继续推进。
2. 两个 Worker 通过 250 毫秒心跳、1 秒心跳有效期和有界轮转分配派单。优先给落后的实例，领先实例对同一轮次退让 50 毫秒后可接手，无需持锁等候。成功消费许可时才记派单数。该轮转策略只覆盖当前两个派单副本，未扩展为任意副本数的通用均衡算法。
3. 事务外读健康状态与 Redis 快照。快照失败时跳过相应 Key。普通分钟窗耗尽会降低在途目标，保留少量未来任务。明确的 HTTP 429 冷却期间停止该账号新派单和查单。已到期未查询的任务会压低目标。Redis 整体不可用时保守暂停，不能无上限堆积。
4. 对每 Key 估算服务秒数 S，取 P50、P90、P95 按 6、3、1 加权上取整。预计查单数取 `max(3, ceil(S/13))`，正常在途目标按账号分钟预算、启用 Key 数、预计查单数和服务时间计算。冷启动先验为 12、72、180 秒，双 Key 冷启动每把目标 12。余额低时靠近 1～4 个缓冲位，已到期积压逐个扣减，实际占用达到动态目标后停止增加。目标是总在途数，已有在途高于缓冲时不会额外放单。数据库在许可事务内复核所有并发桶、资金、模型、价格、健康与显式冷却。
5. 按秒和按条统一用微元比较，并计入实际输入清单。成本优先按总报价，速度优先按预计耗时，均衡使用相对于最低价和最短预计耗时的两项比值等权相加。预计耗时考虑服务时间、占用比例、积压与查单解禁时间。同一 Key 两个等速档取较低价。日志保存候选和分值，无 Key 原文。
6. 站点不可用时，只有尚未提交的新任务换站。在途任务继续等待原站恢复。用户申请时长决定报价，模拟生成耗时只影响轮询与交付。

## 查单的两条路径

- **可通知的渠道**显式开启 `events`，并实现 `provider.ReadyWatcher`。Go 使用网络轮询器复用长连接，每 Worker 每个启用凭证一条 SSE 流。模拟器按 Key 维护到期堆，按最近到期时间唤醒。Worker 收到 ID 后调用 `notify_ready`，只有原绑定、未终态、无正在使用的租约且未冷却的任务才可提前查单。事件本身不含价格或可结算结果。每个 verify 任务只接受一次就绪提示。
- **异常和降级**。流健康时保留 60 秒持久兜底。连接轮换后重新握手，失败时缩短普通兜底到 12 秒并启用自适应轮询，重连按 1～15 秒退避，遇到 429 还需等待响应指定期限。即使错过唤醒，持久租约和到期扫描仍在。断线和进程重启不涉及重发生成请求。
- **普通渠道**使用 `poll_forecast(scope,model)` 聚合同账号、同平台模型最近 24 小时最多 128 个成功回执，按发送到首次发现成功计算，包含检测延迟。少于 20 个样本先等 12 秒，之后每 15 秒。样本充足时 P50 前 15 秒，P50～P90 为 12 秒，接近分位点时缩短到最少 10 秒，P90～P95 为 10 秒，P95 后 15 秒。首查扣除提交响应已花时间。未知结果、限流和网络错误保留专门的退避。
- **共同出口**。按凭证领取有围栏令牌的查单租约。Redis Lua 使用 Redis TIME 一次检查账号 120/分钟、Key 60/分钟及 10/秒、同 Key 同任务 5 秒间隔，并发竞争只在真正取到许可时消耗额度。拒绝或异常不出站。HTTP 429 解析秒值和 HTTP 日期，取最长等待，冷却不能被后来更短的响应或事件覆盖。租约已失效的回执不会修改账务。成功还要经 Transfer 转存并确认交付。

## 本机复现

沿用 README 的 Go、PostgreSQL、Redis、RabbitMQ、Python 和 FFmpeg 环境。下列命令在 relay 目录执行。压测库首次运行要求空库，重复使用同一环境不会自动删除历史任务。多组实验共用专属 PostgreSQL 进程，各自使用不同库、Redis、RabbitMQ、密钥和端口。多实例同时部署时按数据库连接预算分配连接池。

```bash
# 独立回归与 30～600 秒虚拟时钟压测
CHECK_RECOVERY=1 bash scripts/db_check.sh
(cd backend && go vet ./... && go test -race ./...)
(cd backend && go run ./testkit/longrun)
(cd backend && go run ./testkit/longrun -depth 8)

# 新版单账号双 Key。前台仅启动本机服务
export MULTI_POLICY=dual2 MULTI_STRATEGY=balanced MULTI_MAX_INFLIGHT=96
bash scripts/multi_up.sh
# 另开终端，同样设置上述三个环境变量
python3 scripts/keys_run.py
python3 scripts/keys_verify.py
bash scripts/multi_down.sh
```

将 `dual2` 改为 `octa2` 可复现四账号八 Key。`events2` 配合 `python3 scripts/events_run.py` 复现一个事件 Key 和一个轮询 Key，包含断开与恢复。`MULTI_STRATEGY` 取 `cost`、`speed`、`balanced`。实验默认私有文件存储，有 Snap 开发配置时可显式设置 `MULTI_USE_SNAP=1`。本次全链路验证开启了该项。单站新安装读取 .env.example 中的 `RELAY_DISPATCH_POLICY` 与 `RELAY_MAX_INFLIGHT`，老环境未配置时沿用快速模拟时序。账号保护上限在迁移时应用，在线缩容使用 SQL。

历史三策略短任务基线使用 `bash scripts/policy_matrix.sh up`，另一个终端执行 `bash scripts/policy_matrix.sh run` 及 `bash scripts/policy_matrix.sh verify`，结束执行 `bash scripts/policy_matrix.sh down`。该组使用旧模拟器的两次查单完成机制和各站独立延迟，不适合估计真实生成速度。

