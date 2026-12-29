# capramp · 隔离容量实验的 HTTP 驱动

在 `relay` 根目录执行以下命令。驱动仅连接 `127.0.0.1`，不读取 `.env`，不使用系统代理，不跟随重定向。发送租户凭据前逐端口检查 `/healthz` 的 `service=api`、`mode=mock`、`status=ok`。只使用 `scripts/cap_env.py` 建立的独立数据库、Redis、RabbitMQ、本地存储、模拟器及合成密钥。所有阶段串行执行。多阶段共用同一个私有缓存文件，同一时刻只允许一个写入者。

```sh
(cd backend && go test -mod=readonly ./testkit/capramp && go build -mod=readonly -o ../.run/cp/bin/capramp ./testkit/capramp)
drive_relay_capacity() {
  .run/cp/bin/capramp -lab .run/cp/.run/lab.json -cache .run/cp/.run/cache.json \
    -ports 12620 -workers 192 -seed 311 "$@"
}
```

`-ports 12620,12630,12640,12650` 在指定 API 副本间轮转，`-ports 12610` 经过本地均衡器。`-workers` 是压测客户端同时在途的 HTTP 请求上限。每个进程运行一个阶梯，`-out` 必须指向新目录。示例中的 `-prefix` 必须在当前数据库及缓存中唯一，进程中断后也不要复用。

## 分离测量

1. **创建和查询**。关闭 Worker 及 Transfer，只保留 API 和依赖服务。创建经正常的鉴权、报价、冻结及入队链路。按需加阶梯，前述进程退出后再启动下一阶段。下面的创建阶段计划下 1,000 单，随后查询其中已有 ID，最后取消已知未终态单。
2. **全链路**。换到新的隔离实验，启动 Worker 和 Transfer。`-wall` 需与开启真实墙钟计时的模拟站配合。结束后还须等待处理队列、转存和资金流水收敛。
3. `scripts/cap_cases.py` 会给实验加独占锁并收集服务端观测。下面的直接运行命令用于解释参数。执行时不要与该脚本并行，也不要在复用的数据库中重复示例。

```sh
drive_relay_capacity -out .run/cp/demo/create -prefix demo-a -create 100 -duration 10s -limit 1000 -tenants 100
drive_relay_capacity -out .run/cp/demo/read -query 3000 -duration 10s
drive_relay_capacity -out .run/cp/demo/cancel -cancel 100 -duration 15s
python3 backend/testkit/capramp/recompute.py .run/cp/demo/create .run/cp/demo/read .run/cp/demo/cancel
```

```sh
# 另一次隔离实验。六小时输入窗口，每五秒计划一单，同时查询历史状态。
drive_relay_capacity -out .run/cp/demo/soak -prefix soak-1 -create 0.2 -query 5 -duration 6h \
  -model mixed -seconds 0 -wall -1 -active -heavy 60 -limit 1000 -max-lag 2s
```

## 发压时间与迟到审计

默认 `-max-lag 0` 保留严格对照模式。调度器晚于原计划 100 ms 以上、到达阶段截止时间、没有可查询 ID、未终态达到上限或客户端已满时，立即记一笔未发出。严格模式的判定时机早于 HTTP 工作协程实际起发，另统计实际起发晚于计划的次数。

长稳建议显式传 `-max-lag 2s`，每笔计划的起发截止为原定时间加 2 秒，允许 1 ms 至 10 s、精确到微秒。创建、查询和取消流各自保留原始目标速率、订单序号、幂等键、计划时间与上限。短暂停顿时只对尚未发出的请求限速追赶。每条流按目标速率的 1.25 倍限制追赶，低于 500 QPS 的流不积攒突发额度，达到 500 QPS 的流可合并至多 1 ms 的计时器抖动。到达请求上限、客户端忙或没有可用查询目标时，该流允许等到自身截止时间，其他可执行的流继续。实际 HTTP 工作协程也会检查截止时间，过期请求按原因记录且不发送。已发出的 HTTP 请求仍只执行一次，响应等待由 `-timeout` 控制。

例如 `-create 3 -query 25 -duration 840s -max-lag 2s` 始终计划 2,520 次创建和 21,000 次查询。窗口结束后不再增加新计划，仍可在各自的 2 秒截止内发出已经到期的计划。比较服务端版本时，两边使用同一驱动参数。比较驱动时，分别记录严格模式和限时模式的迟到、漏发、窗口内成功数与排空耗时，不能把窗口外的请求算回窗口内吞吐。

仅对客户查询流，`-query-burst 1` 默认沿用上述行为。在 `-max-lag` 大于零时可选 2～4 个令牌，替代查询流原有的计时器合并额度。例如 `-workers 384 -query 25 -query-burst 3 -max-lag 2s -timeout 10s` 允许最多三个已到期且仍在截止时间内的 GET 一起起发，每 32 ms 补一个令牌，上限为三个。没有到期的计划不能提前发送，过期仍记漏发。创建和取消的节流保持不变。这里控制压测客户端发往 Relay 的 GET，供应商查单限额仍独立执行。参数写入 `summary.json` 的 `query_burst`，旧报告缺省按 1 验证。

在 `timing_version=2` 的 `summary.json` 中，每条流满足以下等式。

- `planned = scheduled + unprocessed`。完整计划数等于已处理的计划数加中断前没来得及处理的计划数。
- `scheduled = sent + dropped`。每个已处理的计划仅写一条 CSV 记录，包括决定不发出的请求。
- `missed = planned - sent`。中断后也报告全部未发出的数量。HTTP 请求出错单独计入 `errors`。
- `late_100ms` 是实发中 `start_us - due_us > 100000` 的次数。起发延迟用 `start_lag_p95_ms`、`start_lag_p99_ms`、`start_lag_max_ms`。起发时间按工作协程取得请求并确认未超时计算。该时间包括驱动构建 HTTP 请求前的等待。
- `post_window_sent` 统计起发在输入窗口结束或之后的数量。`planned_p50_ms`、`planned_p95_ms`、`planned_p99_ms` 按实发请求的计划时间至处理完响应计算，覆盖 HTTP 失败。未发出的请求没有可测的响应延迟，独立计数。速率评价同时报告 `window_ok_qps` 和 `ok_qps`。
- 离线复算会重建计划序列和每笔的原始时间，按起发顺序复核追赶上限、截止时间、重复或缺失序号，并逐项对照摘要。旧版数据仍按旧字段校验。增量时间戳以 CSV 微秒精度为准。

## 负载与安全边界

- `-create` 和 `-query` 独立定速，支持小数，每条流从第 0 秒开始发送，`-duration` 边界不再增加新请求。`-orders` 限定计划创建次数，跳过的序号不会重新补入。`-cancel` 只能单独运行，对缓存内已知未终态任务最多各请求一次。取消接口返回 202 需另查终态。
- `-tenants N` 只用前 N 个租户下单，默认全部轮转。`-heavy 60` 令第一个租户承担 60% 的计划订单，其余租户均分剩余计划。按原租户和缓存 ID 查询，`-active` 优先访问尚未观察到终态的 ID。
- `-limit` 是驱动观察到的未终态任务数、请求途中创建数、结果不明创建数之和的上限。没有持续查询时高估在途量。精确在途量、客户余额、采购冻结、最终交付及失败原因用服务端记录复核。
- `-model mixed` 按序轮转 seedance-2.6、seedance-2.5、happywan。`-seconds 0` 按固定种子抽取 15、20、25、30 秒，默认 15 秒。`-wall -1` 固定首两单为 30、600 秒，其余按种子及序号生成约 10% 的 300～600 秒长尾，三个模型常规区间分别为 50～185、75～220、30～100 秒。`-wall 0` 不发计时标签。在相同的种子、模型和参数下，第 N 个计划订单与请求完成顺序无关。对照实验还需对比实际成功受理的序号及服务端故障时间。
- `-faults mixed` 对序号除以 37 余数为 3、9、15、22、28 的订单分别标记查单 429、星创拒单、Pokoo 拒单、生成失败和两站拒单。某站是否解析标记取决于该模拟器支持的故障，引发的实际故障以站点日志为准。`-faults timeout` 单独验证星创建单已受理而回执丢失，避免混入其他场景。
- 创建使用 `<prefix>-<序号>` 幂等键。未收到响应、返回 5xx、408 或无效成功响应时将创建列为未决，不发第二次创建。任务缓存仅在开始与结束时原子更新，异常停进程后必须按前缀核对服务端订单。缓存记录租户名、任务 UUID、幂等键、状态，不包含 API Key。实验换库或换租户后使用新缓存，私有缓存和 `lab.json` 不放进公开报告。

## 复核原始记录

- `events.csv` 每个已处理计划一行。`due_us/start_us/end_us` 是从阶段开始的相对时间。`latency_us` 包含收取并验证 HTTP 响应的开销。`target/tenant/task` 为本阶段目标、实验租户、私有缓存的从零开始的序号。`code=0` 表示没有获取 HTTP 状态码。`start_us=-1` 为计划未发出，原因包括 `client_busy`、`scheduler_late`（超过当前模式的调度时限）、`outstanding_limit`、`no_ids`。跳过不算服务端错误，判定是否达到目标速率时须单列。
- `timeline.jsonl` 按约一秒间隔记录累计计数，末尾另有排空快照。`summary.json` 的 `ok_qps` 按实际运行时间（含 HTTP 排空）计算，`window_ok_qps` 仅算计划输入窗口内收到的成功响应。`p50_ms/p95_ms/p99_ms` 采用最近秩，覆盖所有已发请求，`ok_p95_ms` 等仅覆盖成功响应。创建成功只说明受理成功。`known/active/unresolved` 是本次结束后的全缓存计数。
- `python3 backend/testkit/capramp/recompute.py 目录...` 支持 `events.csv` 或 `events.csv.gz`，重新统计成功率、错误码分布、吞吐、分位数并逐项校验摘要。时戳以微秒截断，起发偏差容许 1 微秒、压线完成按可计入的上下界检查。输出每目录一行 JSON，有差异返回非零。
- 对独立的星创 `[timeout]` 场景，先用 `python3 scripts/cap_receipt.py --prefix 注入前缀` 核验未决数与注入数，再显式加 `--apply`。仅隔离 `relay_cap`，只从相同站点、相同 Key、原 `client_request_id` 可验证的持久回执补报受理事件。通过既有 `converge_dispatch` 唤起原 Worker 查单，单独核对后续转存、最终状态和账务。缺回执或摘要不符的订单保留未决，严禁补发生成。
