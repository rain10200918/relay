# 统一模型与跨渠道调度

[客户工作台](http://127.0.0.1:10510/) · [渠道管理](http://127.0.0.1:10510/admin/#/channels) · [双渠道试算](http://127.0.0.1:10510/admin/#/quote?platform=seedance-2.5&duration=15&refs=2100,3200) · [调度监控](http://127.0.0.1:10510/admin/#/monitor) · [交付压测](unified.html) · [核账数据](unified-summary.json)

## 统一产品

每个视频产品只公布一个 ID。客户仅选择模型、时长和素材，服务端选择具体采购合同与出口。保持现有 720p、单条输出、六种画幅和图片产品。Key、账号、上游任务 ID、原币与合同都在后台保存。

| 客户模型 ID | 输出时长 | 星创上游型号 | Pokoo 上游型号 | 参考图 / 视频 / 音频上限 |
|---|---|---|---|---|
| `seedance-2.6` | 4～30 秒 | `SEEDANCE_26_V3`、`SEEDANCE_26_SECONDS` | `KOKO-seedance-2.6` | 30 / 10 / 10 |
| `seedance-2.5` | 4～30 秒 | `SEEDANCE_25_PER_SECOND` | `KOKO-seedance-2.5-full` | 30 / 10 / 10 |
| `happywan` | 4～45 秒 | `WAN_HAPPYWAN_45_PRIME`、`WAN_HAPPYWAN_SECONDS` | `KOKO-happywan-FLQZ-720p` | 50 / 10 / 10 |

Pokoo 2.5 仅接受 5、6、8、10、12、15、20、25、30 秒。HappyWan 在 Pokoo 合计最多 60 份参考，其余两款最多 50 份。星创可承接的独有规格继续开放。原模型 `gpt-image-2.6` 仍可按图调用。

`GET /v1/models` 获取产品。以下请求体可先发 `POST /v1/quotes`，核对 `authorized_mu` 后附加 `max_charge_mu`，带 `Idempotency-Key` 调用 `POST /v1/videos`。轮询 `GET /v1/tasks/{id}` 获取最终交付地址。通用上传、鉴权和异常码见 [HTTP 文档](http.md)。

```json
{"model":"seedance-2.5","duration":20,"aspect_ratio":"16:9","resolution":"720p","prompt":"日出时镜头缓慢飞过山脊","references":[]}
```

- 客户价沿用既有标准销售合同。每输出秒 ¥0.50，参考视频每段向上取整到秒后按 ¥0.10/秒另计。上例无参考，冻结 ¥10。两条线路无论首选或改派都使用这份销售快照。每笔订单只冻结一次，交付一次才实扣一次。
- 上例星创采购为 20 × 3.96 豆，演示汇率 100 豆/元，折合 ¥0.792。Pokoo 为 53 积分/条，演示汇率 10 积分/元，折合 ¥5.30。参考视频会改变部分星创的采购阶梯。所有金额均按微元及精确原币核对。真实账号交易条件未验证。
- 运营试算比较上游报价，实际派单再核对客户成交价、可用余额、熔断、冷却和容量。15% 毛利底线包含已确认前次净成本及交付费。以 10 秒的 Seedance 2.6 为例，客户价 ¥5 无法覆盖 Pokoo 的 ¥6，若星创停用，报价和建单均返回 `503 route_unavailable`，无余额占用。16 秒的 Seedance 2.5 也只能由星创承接。
- 运营端公开状态仅展示三个系列的候选型号，未经审批的型号不会派单。通过 `python3 scripts/pokoo_snapshot.py --profile unified` 手动刷新 [Pokoo 匿名状态页](https://pokoo.wiki/availability) 的本地快照。接口字段与真实联调前待确认事项见 [Pokoo 记录](pokoo.md)。

## 调度与改派

1. [23 号迁移](../backend/db/23_unified.sql) 将三条 Pokoo 采购合同挂在统一产品下。旧 `pokoo-*` 产品用 `listed=false` 退出新单目录，保留历史合同、身份、账单和在途履约。重试须用原模型、原参数和原幂等键。新建请求改用统一 ID。禁止根据上游名称模糊匹配。
2. 报价调用 `has_offer`。`admit_local` 在冻结事务内根据实际销售金额和参考时长复核，缺少合法线路则整体回滚。调度使用 `route_fits` 和 `route_affordable`，再由 `reserve_dispatch` 复核资金、配额和凭据。临时满载时排队，个别模型窗口满时将当前任务稍后重排，允许其他租户和规格继续前进。
3. 按账号和平台模型观察最近 24 小时至多 128 个成功样本。以 P50、P90、P95 按 6:3:1 计算耗时估值，叠加在途占用、到期查单和 Redis 等待。少于 20 个样本时容量用保守先验，已取得的样本以最高 4 份权重平滑更新预计耗时。提交和查单配额分开。星创模拟账号两把 Key 各限 60 次/分、10 次/秒，账号 120 次/分，同任务至少 5 秒。Pokoo 沿用本地保护设置，正式限额未实测。
4. `cost` 按人民币采购成本排序。`speed` 按预计完成时间排序。`balanced` 在两家可同时接单时比较“采购成本占销售金额比例”与“相对最快线路可节省的耗时占本线路耗时比例”之和，越低越优。各项按万分比整数向下取整。只剩同一供应商时保留既有的相对最低价与最快时间评分。详见 [排序实现](../backend/internal/domain/scheduling/policy.go)。本地默认 `cost`，切换策略需用新配置重启 Worker 及运营服务。以上为本页原实验的排序规则。当前版本还会限制高价通道溢价并按滚动窗口调节在途量，详见[最新调度规则](real.md)。
5. 提交前已知离线直接排除。已发出后仅接受明确的余额或额度拒单、无上游任务号且无收费证据的回执。模拟器确认零采购后，按同一客户订单更换渠道，排除原站所有 Key 和计价线路，最多再派一次。两站都拒绝、无兼容备选、取消或超期则停止改派，按终态解冻。已经接单后继续在原账号、原 Key 查单。超时、无明确拒绝的 429 和响应不明均不可触发跨站重发。查单 429 按冷却和最短间隔中较晚者恢复。
6. 转存成功才交付。缺正式采购单时保留预估与对账，原币账单按来源及修订版去重。后台汇总展示两池资金和最终渠道，尝试详情、拒单和原币回执分别保存在 `attempts`、`dispatch_evidence`、`native_facts`。

## 本地复现

按照 [README](../README.md) 准备 Go、Node、Python、PostgreSQL、Redis、RabbitMQ、FFmpeg 和 Chrome。Python 需要 `psycopg2`、`aiohttp`。本次启停均设置 `RELAY_USE_EXISTING_LAB_PG=1` 和 `MULTI_USE_SNAP=1`，依赖原实验的本机 PostgreSQL Unix 套接字和项目私有 Snap 开发配置。新环境默认使用独立实验 PostgreSQL 与本地文件，若需 S3 请在第一次启动前配置 `.env` 并导出 `MULTI_USE_SNAP=1`。存储读写会产生实际流量。

```sh
(cd admin && npm ci && npm run build)
(cd customer && npm ci && npm run generate)
docker pull rabbitmq:4-alpine
MULTI_POLICY=unified MULTI_STRATEGY=cost bash scripts/multi_up.sh
# 在另一终端执行
node scripts/pokoo_browser.cjs
python3 scripts/pokoo_check.py
python3 scripts/unified_gate.py
```

`unified_gate.py` 仅用于无挂单的 10510 演示，短暂暂停星创模拟入口并自动恢复。`pokoo_check.py` 通过明确拒单验证参考素材、账单缺失后补录、账单重放及退款。可用 `MULTI_POLICY=unified bash scripts/multi_down.sh` 停止演示。10110 旧版演示对应 `MULTI_POLICY=koko`。

三场实验分别使用 `fusedcost`、`fusedspeed`、`fusedbalanced`，端口依次为 10210、10310、10410。各自有独立业务库、Redis、MQ、模拟站和八租户。以下命令逐组运行，首次写入要求专用空库。已有验收数据使用 `--verify-only`，保留历史交易。已跑过的环境不自动清空。并行运行时先准备共用 PostgreSQL，再分别启动各实验。

```sh
# 第一个终端，替换策略名后重复
MULTI_POLICY=fusedcost bash scripts/multi_up.sh
# 第二个终端
MULTI_POLICY=fusedcost python3 scripts/unified_run.py
MULTI_POLICY=fusedcost bash scripts/multi_down.sh
# 三场均完成后
python3 scripts/unified_compare.py
python3 scripts/unified_report.py
```

[客户页](preview/unified-customer.png) · [渠道页](preview/unified-channels.png) · [监控页](preview/unified-monitor.png) · [采购试算](preview/unified-quote.png)

## 本机验收结论

三组分别以 8 租户、双副本 API、Worker、转存与运营进程运行。每组 128 单各发两遍，首波 64 个并发 POST，之后每 6 秒追加 8 单直到第 72 秒。各组包含 43 条 Seedance 2.6、43 条 Seedance 2.5 和 42 条 HappyWan。以下数据从首次开始注入计到最后一笔订单达到终态。等待与交付延迟均用成功交付的 122 笔测量。每组另有 4 笔模拟生成失败和 2 笔双站明确拒绝。

| 策略 | 全程交付/分 | 首派平均等待 | 平均交付 | P95 交付 | 星创 / Pokoo 交付 | 模拟采购 | 单站拒绝改派成功 |
|---|---:|---:|---:|---:|---:|---:|---:|
| 成本优先 | 53.692 | 8.686 s | 40.083 s | 76.100 s | 57 / 65 | ¥398.2136 | 11 |
| 速度优先 | 53.910 | 6.822 s | 35.306 s | 67.556 s | 54 / 68 | ¥408.9136 | 11 |
| 均衡 | 53.806 | 7.885 s | 38.854 s | 78.450 s | 56 / 66 | ¥401.5546 | 14 |

- 768 次有效 POST 共创建 384 笔订单。366 笔成功，18 笔预设失败。三组共计客户冻结 ¥4,246.50，实扣 ¥4,051.50，释放 ¥195，净采购 ¥1,208.6818。无重复受理、重复扣费、账务差异、死锁、挂单或遗留冻结。仍保留 8 笔上游全额退款的财务复核记录。
- 36 笔实际命中单站拒绝的订单均成功改派，星创至 Pokoo 12 笔、反向 24 笔。另 6 笔先后被双站拒绝，均未产生客户或采购实扣。12 次查单 429 的最短实测间隔 5.129 秒。独立的 10510 演示还验收了停站、特殊时长、图片/视频/音频素材、转存、补账与幂等性。
- 426 次派单中 100 次两家同时可选。36 笔成功切站中最长等待 42.528 秒，备用容量会影响交付。三组共记录 49 行 Redis 超时日志，其中成本 10、速度 29、均衡 10。后续正常完成，无越过限流直接查单的策略。两名 Worker 各组分别派发 70/71、72/69、72/72 次。
- 对照实验同机并行，部分时间与构建和浏览器检查重叠。每组运行约 136 秒，冷启动后两站最大在途分别为 24 和 12。星创模拟耗时 30 秒，Pokoo 普通任务首次查单完成。使用同一 5 秒 MP4 样片，实际写入 Snap 开发 S3。数据仅适用于此次模拟环境，不能推算付费渠道的真实速度、成本或长期吞吐上限。
