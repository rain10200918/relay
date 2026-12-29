# 星创渠道本地验收记录 · 四服务重构

星创请求仅进入同机 HTTP 模拟器。客户平台、运营后台、PostgreSQL、Redis、RabbitMQ 和咔嚓 Snap 开发环境 S3 参与本次联调。联调使用预制样片和本地模拟账单，未调用真实星创，未进行线上验收。

[生成调试](preview/studio.png) · [样片结果](preview/result.png) · [模型状态](preview/models.png) · [渠道管理](preview/channels.png) · [调度监控](preview/monitor.png) · [路由模拟](preview/simulate.png) · [采购试算](preview/quote.png) · [计费对账](preview/billing.png)

## 回归范围与结论

重构前保存了本地 39 笔订单的快照。重构后逐笔比对原订单 ID、状态、授权、实扣、释放和退款，六个字段全部一致。原有签名链接仍能下载，内容摘要一致。新增的 30 单中 26 单成功交付，3 单分别模拟生成失败、上游退豆和拒单，另有 1 单主动取消。每笔新增订单的授权额等于实扣加释放，原余额与当前余额的差额等于全部新增实扣之和。

完成第一轮全链路后，整套服务停止再启动，重新执行进程故障和浏览器验收。下表的累计数包含这次复测。[服务职责和启动命令](architecture.md) · [接口说明](http.md)

## 实测结果

| 检查项 | 观察结果 |
| --- | --- |
| 存储和签名 | JPEG 67,083 字节、5 秒 MP4 303,226 字节、1 秒 WAV 88,278 字节，写入 Snap S3 并读回逐字节对比通过。无权限、篡改签名、伪造文件拒绝，两个并发 PUT 只有一次写入，Range 正确 |
| 混合参考 | 图片、视频、音频同单，16 秒 Seedance 2.6 预冻 ¥8.50，选用每条 55 豆的版本。模拟器实际读取全部参考文件 |
| 异常 | 202 按原上游号继续查证。首次查单 429 后冷却重试。拒单、失败和上游退豆均解冻客户费用。暂停时新单拒绝，原单仍可查证 |
| 核账 | 累计扣 10 豆退 1 豆，采购净额 ¥0.09。相同版本重复提交无额外入账，同号改值冲突，退豆超过扣豆拒绝，客户钱包保持不变 |
| 进程恢复 | 取得上游号且 confirming 时单独重启 worker，恢复后沿用同一任务、派发和上游号，24 秒 HappyWan 按条 40 豆，客户流水仅扣 ¥12 一次 |
| 并发 | 24 个客户端线程发送 64 次请求，16 个不同幂等键各重放 4 次。16 笔订单的上游并发峰值 8，15 笔交付，1 笔排队取消且无派发。各笔收费和解冻正确 |
| 进程隔离 | 暂停 admin 时运营接口返回 503，客户余额和型号仍可读。暂停 worker 再重启 api，重放相同请求保留一单和一笔冻结。暂停 transfer 时任务保持 transferring，冻结 ¥5，实扣为 0。恢复后沿用同一派发记录完成交付，仅扣 ¥5 一次 |
| 首次安装 | 在临时空库运行两遍编译后的 `transfer -migrate`。两遍均为 1 个租户、余额 ¥1,000、4 个模型、6 条路由、17 条目录记录 |
| 累计本地库 | 累计 69 单，57 成功、10 失败、2 取消。69 条受理事件均确认发布。重复派发、重复扣款、失败扣款、成功未扣款、成功缺产物均为 0。客户累计实扣 ¥333.30，可用 ¥666.70，客户和采购未结冻结均为 0。钱包、采购、名额、在途数量无账差 |
| 浏览器 | 直连本机服务，用参考图提交、刷新恢复、视频播放和下载，比对文件内容一致。前台另用隔离响应检查中断重试和三种宽度，后台直连检查筛选、价格、六种宽度。后台写入另用实际 HTTP 接口测试 |
| 测试 | 两端构建与类型检查通过，客户 4 项和运营 5 项单测通过。`go vet` 通过，55 项 Go 测试在竞态检测下通过，包含分层依赖检查，星创适配器包语句覆盖率 88.7%。主服务与消息队列在进程外做集成测试。13 份 SQL 在独立空库安装通过，7 组 SQL 业务测试及数据库、Redis 并发用例通过 |

并发用例覆盖了历史上接单和取票的锁冲突场景，保留增量迁移 12。该轮验证幂等、限额与账务正确性，未测生产峰值吞吐量。上游提供固定的 5 秒视频样片或图片，测试不能证明真实生成时长、图像质量或星创实际扣费。

## 如何复测

从项目根目录执行。除 `db_check.sh` 外，先启动应用。请在本地测试实例空闲时按顺序运行，所有订单和文件会保留。运营演练会在本机暂停新单并在结束前恢复。`process_check.py` 会依次停启四个服务，验证中断期间的订单与资金状态。`db_check.sh` 使用独立临时 PostgreSQL、Redis，并需要 Python 3 的 `psycopg2` 库。

```sh
bash scripts/bootstrap_check.sh
bash scripts/db_check.sh
python3 scripts/file_check.py
python3 scripts/check.py
python3 scripts/operations.py
python3 scripts/concurrency.py
python3 scripts/process_check.py
node scripts/browser.cjs
PGHOST="$PWD/.run/pgsocket" PGPORT=58431 PGUSER=relay PGDATABASE=postgres psql -X -v ON_ERROR_STOP=1 -f scripts/audit.sql
```

进程测试会自动调用 `restart_check.py` 生成并核对回执。请保留 `.run/starcreate-mock`，它用于模拟上游持久化。以下命令复测分层依赖、前后台构建和浏览器适配。

```sh
(cd backend && go vet ./... && go test -race -cover ./...)
(cd admin && npm test && npm run check && npm run build && npm run test:browser)
(cd customer && npm test && npm run check && npm run generate && npm run test:browser)
```

## 场景开关

仅本地模拟器识别提示词中的 `[202]`、`[429]`、`[fail]`、`[reject]`、`[refund]`。`[timeout]` 模拟受理后丢失回执，`[submit429]` 模拟提交阶段限流。无上游号时按受理不明处理，不重新 POST。相关风险会保留，须单独核查，不能依赖客户解冻推定上游未收费。
