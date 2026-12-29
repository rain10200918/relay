# 本地双副本压测

该环境用来分别观察入口、队列、星创模拟任务和资金流水。只绑定 127.0.0.1。原本的 8810 演示环境可以继续使用。请只在独立压测环境空闲时跑故障、取消和限额实验。

## 环境

| 角色 | 共享入口 | 实例 1 | 实例 2 |
| --- | --- | --- | --- |
| 客户 API | 8910 | 8920 | 8930 |
| 运营 Admin | 8912 | 8922 | 8932 |
| 异步 Worker | 通过 PG 和 RabbitMQ 协作 | 8924 | 8934 |
| 素材与交付 Transfer | 8913 | 8923 | 8933 |

客户请求走 [8910](http://127.0.0.1:8910/)，后台走 [同源入口](http://127.0.0.1:8910/admin/#/monitor)。[8915](http://127.0.0.1:8915/healthz) 显示 HTTP 各副本是否可用及累计请求数。代理每 200 毫秒检查一次，轮询转发，不自动补发业务 POST。Worker 的进度要用数据库和进程日志核对。星创模拟器单独运行于 8911，模拟器与本机四个服务只使用本机地址。模拟器仅收到预置压测数据。

独立运行目录 `.run/b` 包含自己的 `.env`、PostgreSQL、Redis、回执、二进制文件、日志和样本统计。PG 使用独立 Unix 套接字，连接上限 140，保留 WAL 和默认持久性，启用 pg_stat_statements。PG 死锁检测阈值仅在本压测库设为 250ms，便于记录锁等待。独立 RabbitMQ 容器 `relay31-bench-mq` 使用回环端口 56832。入口和密钥不与 8810 混用。此环境与日常开发环境共享本机硬件。

## 优化版全量对照

[优化后结果](performance.md) · [优化前基线](bench-results.md) · [交互式对比](performance.html)

新版使用 14 至 17 增量，启动后选择下面两种运行方式之一。首次完整实验使用 `python3 -u scripts/bench_suite.py`，按既定顺序完成所有场景，并验证 4,885 笔订单、客户资金、采购、有效名额、死锁和终态。它要求新建的测试目录，已存在的库及历史 JSON 不会被清空。此前单独启动了 normal 时，可以用 `--await-normal` 等第一批的 64 单全部交付后继续。两次实验之间应保留快照，避免覆盖。

实验在 normal 后等待之前的 Redis 窗口自然过期。admission 结束后先测队列残留，再等旧查单用量离开滚动窗，送入 4 单 probe。紧接着启动 mixed，确保本轮和原基线一样继承 8 次查单用量。全程使用真实时钟、未清空限流键、未加额度。读压测以最后一次四服务全部恢复健康的读测试为准。

对比两个指标目录可独立运行 `python3 scripts/bench_compare.py 旧目录/metrics 新目录/metrics comparison.json`。它不需要数据库、密钥或网络。核验同一场景的订单数、状态、授权、实扣、解冻、采购路由、受理消息、并发与拒绝情况，核对最终全库检查项，再输出对照数据。视频原配置并发 128 但仅有 100 次请求，文件名改为实际并发 100，比较使用 JSON 字段。

## 启动

需 [README](../README.md) 中的工具、已缓存 Docker 镜像 `rabbitmq:4-alpine`、PostgreSQL 的 pg_stat_statements 扩展和 Python psycopg2。网页预览需要已构建好的前后台。macOS 的 Unix 套接字有长度限制，若工作区过深请使用短目录。以下从 relay 根目录执行。

```sh
BENCH_USE_SNAP=1 bash scripts/bench_up.sh
```

首次创建环境加 `BENCH_USE_SNAP=1` 才会从项目 `.env` 引用原开发存储配置。Snap 真实读写会消耗网络和空间，使用原来的独立对象前缀和随机对象名，不清理对象。省略此选项时，新环境使用本机文件。已创建环境会保留原存储绑定。启动器不读取用户的真实星创密钥。不要向公网映射任何端口。另开终端执行下面的命令。

```sh
python3 scripts/bench_cluster.py status
python3 scripts/bench_run.py normal
python3 scripts/bench_run.py reads
python3 scripts/bench_run.py chaos
python3 scripts/bench_run.py admission
python3 scripts/bench_run.py probe
python3 scripts/bench_diagnose.py
python3 scripts/bench_run.py mixed
python3 scripts/bench_run.py media
python3 scripts/bench_run.py audit
```

| 场景 | 观察内容 |
| --- | --- |
| normal | 128 并发、512 请求、64 个独立键，逐单处理到终态。等待约两到三分钟 |
| reads | 多档余额、模型、报价、后台查询。程序解析响应体，未把 HTTP 状态码单独作为成功依据 |
| chaos | 确认有上游号后强停一个 Worker、一个 API 和一个 Admin。为定位转存租约，先暂停第二个 Transfer，待第一个领取任务后强停，再启动第二个。含 202、429、退豆、拒单、失败。转存租约已从 120 秒改为 10 秒，慢存储每 3 秒续租一次 |
| admission | 暂停两个 Worker，量受理与冻结。视频保持在途 100，图片阶段仅把压测租户上限临时升到 1,000。每一批通过真实 HTTP 取消，校验冻结和余额，最后恢复限额及各实例。等待受理事件发布 |
| probe | 紧接 admission 测试。记录取消后残留队列对 4 笔新单的影响，新版随终态立即清除队列项，受理波次结束后和追加前均应为零 |
| mixed | 正常配置下同时提交 48 个 5 秒请求和 48 个 16 秒请求，记录每秒的 Redis 滑窗、并发和任务状态。需压测钱包余额至少 ¥504 |
| media | JPEG、MP4、WAV 混合参考与下载核验、报价冲突、失败及重放回归 |
| audit | 读同一数据库快照，核对客户、采购、调度和异常 |
| bench_diagnose.py | 对单个任务详情 SELECT 做只读 EXPLAIN ANALYZE，对照文本和 UUID 等值条件，不修改业务查询 |

每次实验在 `.run/b/metrics` 写入独立 JSON。结果使用闭环并发，计时包含 HTTP 及响应解析。`rps` 包含错误，`ok_rps` 只统计业务响应符合预期的请求，`unique_rps` 统计每秒返回的不同任务 ID。只有新幂等键都对应新建订单时才可把最后一项当作新单速率。相同前缀会重放。两次实验间不会清空真实的限流窗口或订单历史。获得干净的限流对照时，等待前一轮最后一次查单过去 60 秒。运行多轮会消耗模拟余额。请按上表顺序在新测试库执行全套实验，admission 单独需要至少 ¥250 的可用模拟余额。需要从零复测时可用一份新的项目副本，停止前一个压测环境以腾出固定端口。

```sh
# 单独管理某个副本
python3 scripts/bench_cluster.py restart worker1
python3 scripts/bench_cluster.py status

# 按订单创建时间核账，默认全库，时间参数可省
PGHOST="$PWD/.run/b/.run/pgsocket" PGPORT=58431 PGUSER=relay PGDATABASE=postgres \
  psql -XqAt -v ON_ERROR_STOP=1 -v since=2026-12-23T00:00:00Z -f scripts/bench_audit.sql

# 停掉整个独立环境，保留本地库、结果和对象
bash scripts/bench_down.sh
```

`bench_audit.sql` 的 window 为选中时段创建的订单，global 始终为整库。`close_span_s` 从第一笔事务开始算到最后一笔授权关闭。客户和采购的金额均为微元。`sent_peak` 为按派发许可消费和释放事件重建的在用名额峰值。不同桶统计同一任务时不相加。`poll_claims` 是本地领取次数，包含限流延后，不能视为实际调用上游的次数。

## 视频短批交替对照

准备两个目录，分别存放历史版与当前版本的本机程序。历史版至少含 `api` 和 `transfer`，当前版还需 `balancer` 和 `load`。可在相应源码的 `backend` 内编译到独立目录，保留旧二进制或原始压测数据后再升级。本实验只用临时 PostgreSQL、回环代理和每个版本的两个 API，不启动 Worker，不读写 S3。需要空闲的 9110、9115、9120、9130、9210、9215、9220、9230 端口，Python 需安装 psycopg2。

```sh
# 在新版本项目根目录执行。OLD_BIN 指向保存下来的旧版程序目录。
mkdir -p .run/candidate
(cd backend && go build -mod=readonly -o ../.run/candidate/ ./cmd/... ./testkit/load ./testkit/balancer)
python3 -u scripts/bench_pairs.py "${OLD_BIN:?请指定旧版程序目录}" .run/candidate .run/pairs.json
```

两边均先用 100 单预热，之后每档 8 轮，每轮 100 个新键，交替交换版本顺序和并发档次顺序。每批检查 250 元冻结并通过 HTTP 撤单。汇总用成功数除以各批受理时间之和，延迟展示批次 P95 的中位数。旧版无 Worker 时会保留已取消队列项，因此这组实验包含取消历史逐渐增长的影响。

## 回归与升级

- `CHECK_RECOVERY=1 bash scripts/db_check.sh` 在临时库运行 SQL、并发调度、Redis 与 55 单恢复扫描测试，需将 Go 放入 PATH。恢复扫描单独使用空白库和 Unix 套接字。
- `TRANSFER_BIN="$PWD/.run/candidate/transfer" bash scripts/bootstrap_check.sh` 在空库重复运行初始化，验证迁移登记与初始余额。
- 在服务停写且已备份的库副本上，先运行 `scripts/bench_audit.sql` 保存结果，再从同一工作目录运行新版 `transfer -migrate` 两次，核对迁移记录、任务及账务行摘要、队列中非终态任务和审计结果。若历史库有终态残留，升级只应删掉对应队列项。报告中的旧库已排空。


### 结算后重放

全套测试通过后，可运行 `python3 scripts/bench_replay.py`。它只对 8910 本地模拟环境的原始 64 个已结算幂等键发起请求。512 次同内容提交必须返回原 ID，64 次将时长从 5 秒改到 6 秒的提交必须返回 HTTP 409 以及 `idempotency_conflict`。检查全库审计和渠道事件没有变化、无待转存项，结果写入 `*-live-audit.json` 和 `*-replay-check.json`。
