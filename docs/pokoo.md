# 历史记录 · 第 22 号迁移的独立产品验收

> 当前项目已升级到 [统一模型和自动选路](unified.md)。下文的 `pokoo-*` 新建订单、演示售价和测试命令仅用于复核旧版记录。

## 本次范围

仅接入 HappyWan、Seedance 2.6 和 Seedance 2.5。每个系列选择一个同时接受图片、视频和音频参考的 720p 版本。既有星创订单沿用原产品、币种和路由。Pokoo 的生成、查单和账单走本机协议模拟器，未使用真实账号发起生成。

| Relay 模型 | Pokoo 上游 ID | 可选输出时长（秒） | 图 / 视频 / 音频 / 总数上限 | 模拟采购积分 / 条 | 演示售价 / 条 |
|---|---|---|---|---:|---:|
| `pokoo-happywan` | `KOKO-happywan-FLQZ-720p` | 4 至 45 的整数 | 50 / 10 / 10 / 60 | 55 | ¥7.50 |
| `pokoo-seedance-2.6` | `KOKO-seedance-2.6` | 4 至 30 的整数 | 30 / 10 / 10 / 50 | 60 | ¥8.00 |
| `pokoo-seedance-2.5` | `KOKO-seedance-2.5-full` | 5、6、8、10、12、15、20、25、30 | 30 / 10 / 10 / 50 | 53 | ¥7.00 |

三个型号均支持 16:9、9:16、1:1、4:3、3:4、21:9。Relay 要求显式填写时长和画幅，按条报价，单条参考视频仍受平台长度限制。HappyWan 选择 FLQZ 是为了支持参考视频。Seedance 2.5 使用目录明确列出的九档时长，前端、报价、建单和上游请求均校验。

### 状态与合同分开维护

[公开状态页](https://pokoo.wiki/availability)和[公开目录](https://pokoo.wiki/api/public/bootstrap)在 2026-12-24 09:28:13（北京时间）的快照中，这三个系列共有 17 个型号，表中三个的公开状态均为可用。其余 14 个仅供运营查看。后台展示网站的更新时间、分桶、样本和公告，客户只可调上述三个 Pokoo 型号。

- 手动执行 `python3 scripts/pokoo_snapshot.py --profile koko` 匿名读取 `/api/public/model-availability` 和 `/api/public/bootstrap`，筛选系列、核对价格及计费方式后原子更新演示缓存。八租户环境用 `--profile pokoo`。读取或校验失败保留旧文件。未联网时可使用编译内置快照。
- 运营端 `GET /control/pokoo/availability` 需运营权限，`items[].approved` 和 `platform` 以本地合同为准。页面“重新读取”只读本地状态。刷新快照不会自动改价、增加路由或更换在途任务的型号。
- [上游接口文档](https://pokoo.wiki/api-docs)中的 `GET /v1/models` 和 `GET /v1/balance` 按账号鉴权。适配器解析 `points`、`price_cny`、`billing_mode`、`available`、`spec_hash` 等字段。当前用模拟账号校验目录。真实启用前仍需核对专属价、规格映射、余额、限额及对外素材链接可达性，确认后发布采购版本。演示环境没有付费生成开关。

## 客户调用

通用的鉴权、上传和任务返回结构见 [HTTP 接口](http.md)。在 10110 环境使用 `.run/mko/.env` 中的客户密钥。以下示例只访问本机，按响应中的任务号查单。

```sh
base=http://127.0.0.1:10110
RELAY_API_KEY="$(sed -n 's/^RELAY_API_KEY=//p' .run/mko/.env)"
auth="Authorization: Bearer $RELAY_API_KEY"
body='{"model":"pokoo-happywan","duration":10,"resolution":"720p","aspect_ratio":"16:9","route_class":"standard","prompt":"海面晨光","references":[]}'
curl -fsS "$base/v1/quotes" -H "$auth" -H 'Content-Type: application/json' -d "$body"
order_key="$(uuidgen)"
curl -fsS "$base/v1/videos" -H "$auth" -H 'Content-Type: application/json' -H "Idempotency-Key: $order_key" -d "$body"
# 将 task_id 设为上一步响应中的 id
curl -fsS "$base/v1/tasks/$task_id" -H "$auth"
```

调用方可在确认报价后把 `authorized_mu` 写入建单请求的 `max_charge_mu`。同一订单重试复用相同幂等键和请求体，改参重试返回 409。成功后通过 `outputs` 的临时地址下载。参考文件先上传并等待就绪，再在 `references` 传入同租户的文件，例如 `{"type":"video","role":"reference_video","file_id":"<文件 UUID>"}`。转存服务生成限时签名链接。适配器将参考素材分别写入 `images`、`videos`、`audios`，将画幅转为 `ratio`、分辨率转为 `720P`。

## 调度与资金处理

1. `backend/db/22_pokoo.sql` 安装渠道合同校验和本地初始化函数。平台模型与上游 ID 分离。采购币种 `KOKO_POINTS` 与星创豆独立核销，演示汇率为 10 积分兑换 1 元。每个金额字段 `_mu` 表示人民币微元。客户冻结、采购预占各记一份，参考素材与输出时长不另计价。
2. `POST /v1/videos` 异步受理。未确认上游支持 `client_request_id` 去重。发出后若受理状态未知且缺少上游任务号，留待核查，禁止盲重发或直接切站。已受理任务绑定原渠道、凭据、合同及上游 ID。
3. 未确认 Pokoo 支持任务就绪事件，使用 `GET /v1/videos/{id}` 轮询。账号及 Key 各有 Redis 配额，查单与提交分开。普通轮询间隔使用 Relay 的保护策略，429 按 `Retry-After` 和本地最短间隔中较晚的时间恢复。限额是本地设置，尚未由 Pokoo 账号实测。
4. 成功后受控拉取 `/v1/videos/{id}/content` 等允许的结果路径，转入平台存储再交付。失败释放客户冻结。上游缺少账单时保留估算，补到账单后确认采购，同版回执重复到达只记一次。全额退款仍保留 `poll_refunded` 财务复核记录。

## 复现

按 [项目说明](../README.md) 准备 Go 1.26 以上、Node/npm、Python 3.11 以上和 psycopg2、PostgreSQL、Redis、Docker、FFmpeg、Chrome。在项目根目录运行。首次启动默认使用本地文件，如需复用已在 `.env` 配好的 Snap 开发存储，启动前设置 `export MULTI_USE_SNAP=1`。已有实验库沿用初始存储配置。测试会实际读写该存储。

```sh
(cd admin && npm ci && npm run build)
(cd customer && npm ci && npm run generate)
docker pull rabbitmq:4-alpine
MULTI_POLICY=koko bash scripts/multi_up.sh
```

保持服务运行，另开终端执行 `python3 scripts/pokoo_check.py` 和 `node scripts/pokoo_browser.cjs`。如果 `.run/tone.wav` 存在，回归还会上传该音频。停止使用 `MULTI_POLICY=koko bash scripts/multi_down.sh`。八租户环境独立运行，10010 仅提供客户 API，10012 提供运营 API。

```sh
MULTI_POLICY=pokoo bash scripts/multi_up.sh
# 另开终端，--restart 仅重启该实验的 Pokoo 模拟站
python3 scripts/pokoo_check.py --multi --restart
MULTI_POLICY=pokoo bash scripts/multi_down.sh
```

本次验收机器为避免新增 PostgreSQL 实例占用系统共享内存，启停两套环境均另设 `RELAY_USE_EXISTING_LAB_PG=1`，并使用 `MULTI_USE_SNAP=1`。依赖 `.run/m/.run/pgsocket` 对应的本机实验实例，数据分别位于 `relay_koko` 和 `relay_pokoo`。全新安装使用默认独立实验配置即可。其他演示默认不初始化 Pokoo。手动设置 `RELAY_POKOO_MOCK=1` 运行迁移后，已写入的合同仍会保留。

## 验收记录

| 环境 | 每轮提交 | 去重订单 | 成功交付 | 预设失败 | Pokoo 模拟采购 | Pokoo 客户实扣 |
|---|---:|---:|---:|---:|---:|---:|
| 单租户，含 1 笔星创回归 | 14 | 7 | 5 | 2 | 228 积分 | ¥30.50 |
| 八租户，四服务各双副本 | 54 | 27 | 25 | 2 | 1,404 积分 | ¥188.00 |

两种环境各运行两轮。扣除 2 笔星创回归，共 66 笔 Pokoo 订单，58 笔交付、4 笔模拟余额不足、4 笔模拟失败全额退款。模拟采购净额 3,264 积分，客户实扣合计 ¥437.00。客户冻结和采购预占均归零，钱包、资金池和并发计数核对无差异。4 笔退款保留财务复核记录。八租户末轮的 429 指定等待 2 秒，同任务实测间隔 5.189 秒。重启模拟站后，1 笔在途任务复用原 ID 交付。另验证了跨租户访问拒绝、缺账单补录及重复回执。

图片、视频、音频都通过签名地址读取，产物经 Snap 开发存储转存并校验。模拟器返回固定 5 秒 MP4，结果仅说明协议、存储与账务流程通过。真实生成质量、耗时、账号价格和吞吐有待独立验证。

[两轮数据](pokoo-acceptance.json) · [模型状态截图](preview/pokoo-models.png) · [型号详情](preview/pokoo-detail.png) · [采购试算](preview/pokoo-quote.png) · [客户报价](preview/pokoo-customer.png)
