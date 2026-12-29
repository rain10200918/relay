# 容量试验复现与数据审计

## 离线复算

解压“压测原始数据与复算”包，在包含 `baseline.zip` 和 `results` 的目录运行。使用 Python 3.11 或更高版本，基准机为 Python 3.12。离线复算使用标准库，不需要 Go、Docker、密码和网络。保持断言打开。先核对包内 SHA-256，再生成新的结果文件，不要修改原始数据。

```sh
shasum -a 256 -c SHA256SUMS
python3 -B relay/scripts/cap_recompute.py results --archive baseline.zip > checked.json
cmp checked.json results/recomputed.json
python3 -B relay/scripts/cap_steps.py results > steps.json
python3 -B relay/scripts/cap_pair.py results > pair.json
python3 -B relay/scripts/cap_report.py --results results --out rebuilt.html --standalone
```

打开 `results/report.html` 可离线按组查看并跳转至证据。独立版 HTML 内嵌摘要，证据索引只用于检索文件名。若只复制一个文件，应使用独立版。时间戳以事件时间为准，重建时本地时区可能改变页头时间显示。`cap_recompute.py` 非零退出时保留断言现场。`--partial` 专用于采样过程，验收不得使用。复算通过代表证据一致，某档达不到性能门槛也会被原样报告。

|原始数据|用途|
|---|---|
|`baseline.zip`|原始发布包，SHA-256 为 `9de14b6499f515650e47f60bf9fc3f1a30b5efd12df1c59442c24d09085a69a9`。校验回放冻结源码|
|`results/replay/{clock,serial}.json`|逐轮与逐单模拟输入、选择、时延和成本。子目录为迭代过程，不进入最终排名|
|`组/阶段/http/events.csv`|每次发压动作及漏发，序号、计划、起止为相对微秒，按实际发送算延迟。`timeline.jsonl` 与 `summary.json` 为窗口和驱动摘要|
|`phase.json`、`end.json`、`final.json`|初始与终止状态、阶段耗时。中断的阶段无正常 final，另有恢复取证|
|`resources.jsonl`、`runtime.json`、`queries.json`|进程与容器、Redis、MQ、Outbox、锁、Go 运行时、连接池和 SQL 聚合。部分采样缺失在原始数据中保留|
|`orders.csv.gz`、`receipts.json`、`audit.json`|按尝试导出终态、时间、账本、票据、模拟器轮询计数与独立持久回执的核对摘要。金额单位为微元，客户侧按租户与幂等键去重，采购按尝试累加|
|`permits.csv.gz`、`limits.json`|由专用 Redis AOF 提取去标识化许可。按实际微秒计算四种滚动窗口。只在有上游尝试的组核对|
|`faults.jsonl`、`cooldown.json`、`recovered.json`、`ambiguity.json`|故障时间、最短冷却、模拟器凭据核验汇总和请求超时后的提交归属。无对应场景的组可没有这些文件|
|`results/plans`、`results/tests`|计划对照、Go 测试事件与 SQL 测试清单。`go.jsonl` 仅保留运行与结果事件，排除调试输出|

`base-*` 为原版，`trial-*` 为排查性能回退的中间版本，`small-s01` 与 `base-s01` 同为 24 单。`new-s*` 为账号数量，`new-w*` 和 `new-t*` 为 Worker 和 Transfer 副本数量。`soak` 是跨适配器修订前，`soak-final` 是修订后。`overload` 为宿主过载时中断的升压组，幂等键仍保留原始 `steady-rate` 前缀。两次实验使用独立库，不能跨组用这个前缀合并订单。`trial-s100/drain`、`overload/drain` 和 `overload/drain2` 仅用于恢复观察，排除在正常吞吐之外。试跑 `smoke` 不算独立正式测点。原始导出不含数据库镜像、明文钱包凭证或模拟器私密快照。独立回执完整性依赖运行时导出，离线无法重新调用模拟上游签发证明。

## 重跑服务端实验

在全新解压的源码副本中运行。每次使用新的隔离工作目录和独立测试引擎，已有实验目录请保留。运行脚本会主动断开专用测试连接、重启模拟进程、停启专用 Redis 和 RabbitMQ，并按阶段归档。不能复用业务库、运行中的同名容器、存储或旧压测凭据。无需项目 `.env`。本机实验默认 PostgreSQL 127.0.0.1:58439、RabbitMQ 127.0.0.1:56890、Redis Unix socket 和 126xx 至 128xx 的模拟服务端口。预留充足磁盘，脚本在阶段切换时检查可用空间。固定源码基线放在独立 `orig` 目录。

已具备条件包括 macOS、Go 1.26、Python 3.12（psycopg2、redis）、PostgreSQL 客户端、redis-server、redis-cli、openssl、nc、Docker 及本地镜像 postgres:16-alpine 和 rabbitmq:4-alpine。预先准备源码 go.sum 对应模块缓存，测试阶段默认禁用网络依赖下载。令源码的 `relay` 目录与上节的 `baseline.zip` 同级。每次只运行一条串行测试，先完成服务构建再启动发压。初次可只跑 test、build、faults-final。

```sh
cd relay
set -eu
umask 077
mkdir -p .run/cp/orig .run/cp/bin
unzip -q ../baseline.zip 'relay/backend/*' -d .run/cp/orig
export CAP_PG_TCP=1
export PATH="$PWD/.run/go/bin:$PATH"
export GOCACHE="$PWD/.run/gocache" GOMODCACHE="$PWD/.run/mod" GOPATH="$PWD/.run/gopath"
export GOPROXY=off
bash scripts/cap_infra.sh
(cd backend && go build -mod=readonly -o ../.run/cp/bin/ ./testkit/capramp ./testkit/capmq)
python3 -B scripts/cap_suite.py test base
mkdir -p .run/cp/measured .run/cp/first
cp -R backend .run/cp/measured/
(cd .run/cp/measured && patch -p1 < ../../../scripts/cap_before_retry.patch)
cp -R .run/cp/measured/backend .run/cp/first/
(cd .run/cp/first && patch -p1 < ../../../scripts/cap_before_diversity.patch)
python3 -B scripts/cap_env.py build --backend .run/cp/first/backend
python3 -B scripts/cap_suite.py api mixed scale replicas inflight faults soak
python3 -B scripts/cap_env.py build --backend .run/cp/measured/backend
python3 -B scripts/cap_suite.py faults-final soak-final saturation steady reverse reverse-stale lower reverse-repeat
python3 -B scripts/cap_suite.py build save-retry faults-retry confirm safe
```

离散回放命令见[调度试验](calibration.md)，新结果放到 `.run/cp/results/replay`，校验参数指向原始 baseline.zip。上面的流程按对应测试版本构建。`cap_before_retry.patch` 对应最后一轮本地回执保存补丁之前的版本，`cap_before_diversity.patch` 进一步回退到首轮长稳版。反向测试保留停用 Admin 的健康过期样本 reverse-stale，并以启用 Admin 的 reverse-repeat 单独核对。归档过程基于给定版本，未包含人工触发的主机过载。不要人为制造主机过载。为了比较中间版，可再复制第一轮 backend 到另一个临时目录，仅在该副本应用 `cap_trial.patch`，用 `cap_env.py build --backend` 编译该目录并用独立组名测量。补丁不可应用到工作源码。`cap_plan.py` 的 ANALYZE 只在由归档库复制的专用克隆里执行。SQL 测试覆盖层仅切换专用测试库地址和名称。压测构建覆盖层修改端口、采样及实例配置等实验支持项，调度与结算仍由对应版本执行。

每次完整重跑实测耗时超过 12 小时。正式组跑完、回放结果放妥后，执行 `python3 -B scripts/cap_recompute.py .run/cp/results --archive ../baseline.zip` 及 `python3 -B scripts/cap_report.py`。若存在意外中断，须先核实未决订单与回执，保持原有数据库和归档，不可将未完成组当作达标样本。所有延迟和吞吐随硬件、系统同机负载变化，只有离散回放结果和原包离线复算预期逐字节一致。
