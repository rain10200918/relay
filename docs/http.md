# 映流 Relay · 已实现接口

默认本机根地址 `http://127.0.0.1:8810`。`GET /healthz` 为公开存活检查。所有登录、密钥和用户管理 POST 均使用 `Content-Type: application/json`。门户禁止发单和联调报价，已登录后请求 `POST /v1/videos`、`POST /v1/images/generations`、`POST /v1/quotes` 会返回 403。文末保留独立实验协议。金额为人民币整数微元，1 元等于 1,000,000 微元。

## 登录、注册与恢复

用户前缀为 `/v1`，管理员前缀为 `/control`。两种身份分别使用 24 小时 HttpOnly、SameSite=Strict 会话，路径分别限定在各自前缀。首次访问静态页面不会签发凭据。管理员只通过[数据库手动添加](../admin/README.md#手动添加管理员)。管理端打开时仅检查 `GET /control/auth/me`，未登录返回 401 并显示登录页。账号以小写邮箱识别，当前不发送邮件、不验证邮箱归属。密码为 10～128 个字符，使用随机盐和 [Argon2id](https://cheatsheetseries.owasp.org/cheatsheets/Password_Storage_Cheat_Sheet.html) 保存。会话令牌、恢复码及自助 Key 仅持久化摘要。

| 方法与路径 | 请求与结果 |
| --- | --- |
| `POST /v1/auth/register` | `{name,email,password}`。新客户、租户、零余额钱包和会话在同一事务创建，返回 `{user,recovery_code}` |
| `POST <前缀>/auth/login` | `{email,password}`，返回 `{user}` |
| `GET <前缀>/auth/me` | 当前身份，过期或停用返回 401 |
| `POST <前缀>/auth/logout` | `{}`，撤销当前会话并过期对应 Cookie |
| `POST /v1/auth/profile` | `{name}`，更新显示名 |
| `POST <前缀>/auth/password` | `{current_password,password}`，撤销全部浏览器会话并返回新恢复码 |
| `POST <前缀>/auth/reset` | `{email,recovery_code,password}`，一次性恢复码重置，撤销全部会话和该客户所有旧 Key，返回新恢复码 |

## 客户 Key 与隔离

仅客户浏览器会话可以访问 `GET /v1/keys`、`POST /v1/keys`、`POST /v1/keys/{id}/update` 和 `POST /v1/keys/{id}/revoke`。创建和编辑使用 `{name,scopes,expires_at,daily_limit,limit_mu}`，编辑另传 `enabled`。到期时间使用 RFC3339 或 null。每个客户最多保留 100 把未吊销 Key。创建时返回 `{key,secret}`，后续只返回前缀和元数据。停用可恢复，吊销不可逆。

应用调用传 `Authorization: Bearer <secret>`。提供无效 Bearer 不会回退到浏览器会话。Key 不可访问账号、密钥或管理端。租户由服务端根据有效凭据解析，忽略来自请求头的租户声明。

| 权限 | 接口 |
| --- | --- |
| `catalog` | `GET /v1/catalog`、`GET /v1/models` |
| `files` | 登记、上传、完成、查看素材。`/v1/files/{id}/content` 还需该租户对应的有效签名 |
| `tasks` | `GET /v1/tasks`、`GET /v1/tasks/{id}`、视频及结果查询、`POST /v1/tasks/{id}/cancel` |
| `billing` | `GET /v1/balance`、`GET /v1/usage?after_seq=0`，后者按序返回 charge、refund、credit、debit，每页最多 100 条 |

`daily_limit` 按 UTC 自然日计数，含授权通过后的业务失败，超限返回 429。`limit_mu` 为累计消费上限，冻结时合并未结冻结和扣款净额检查。两项填 0 均表示不限。用户与管理员只能看到该 Key 的累计调用、今日调用、最近使用时间及已结净消费。Key 过期、停用或吊销返回 401，缺少权限返回 403，他人资源按不存在处理。

## 管理员用户管理

`GET /control/users?q=&page=1` 按邮箱、名称、用户或租户 ID 搜索客户，每页 20 人。`GET /control/users/{id}` 返回用户、未吊销 Key 和最近 100 条流水。以下写操作均需管理员会话并记入审计日志。

- `POST /control/users/{id}/update` 提交 `{enabled,max_outstanding}`，在途上限 1～10000。停用撤销全部会话并阻断 Key，恢复后须重新登录，未过期且未停用、未吊销的 Key 可恢复使用。
- `POST /control/users/{id}/adjust` 提交 `{request_id,delta_mu,reason}`。同租户同一 UUID、金额和原因重试只入账一次。金额为非零有符号整数，扣减仅动用可用余额。冲突或余额不足返回 409。
- `POST /control/users/{id}/keys/{key_id}/revoke` 永久吊销该用户的指定 Key。

## 进程拆分后的兼容性

调用方仍使用 8810。客户订单接口由 API 处理，`/control/*`、`/admin/*` 由运营进程处理，`/v1/files`、其子路径及 `/objects/*` 由转存进程处理。目的服务独立核验会话或签名。进程暂不可达时，同源入口返回 503 和 `service_unavailable`，流已开始时遇到中断应重新获取链接或按 Range 续传。单一 `/healthz` 只代表所属进程存活，整体检查用 `python3 scripts/services.py status`。

## 客户实时目录

`GET /v1/catalog` 使用客户会话或客户 Bearer Key。网关转发至管理进程，在目的端一次性完成客户鉴权及用量统计，只输出统一模型投影。客户打开页面不会触发逐 Key 查账。公开信息通过短期缓存合并并发请求，账户目录由管理服务在保存密钥后以及每 5 分钟更新。同渠道未绑定密钥时使用公示。绑定后仅使用有效的已验证目录，不使用本地模拟商品补位。认证失败、正在同步或目录超过 6 分钟的账户不参与选择。上游读取异常可返回部分型号和 `warnings`，均不可用时 `data` 为空。管理进程断连时返回 503。

| 字段 | 语义 |
| --- | --- |
| `fetched_at`、`data[].observed_at` | 本次目录组装时间、对应公示或账户观测时间 |
| `data[].id`、`variants`、`source` | 统一 ID、去重版本数、所选版本来源 `public` 或 `account` |
| `status`、`available` | 状态包括 `available`、`flaky`、`listed`、`maintenance`、`soldout`、`unavailable`、`unknown`。`listed` 仅确认上架。布尔值表示可选用此版本编辑草稿，不承诺生成可用 |
| `resolutions`、`aspect_ratios`、`durations`、`min_duration`、`max_duration`、`max_images`、`max_videos`、`max_audios` | 取单个版本的规格。参考素材上限缺省表示未提供。离散时长优先于范围 |
| `sale_prices[]` | 当前可选分辨率的有效平台售价。字段为 `resolution`、`billing`、`unit_mu`。未定价的规格不返回价格条目，全部未定价时返回 `[]`。无上游报价或内部规则 |
| `metrics` | 对应版本公示的 `window`、`success_rate`、`avg_seconds`，以及 `minutes` 覆盖时段和 `trend` 状态序列。当前无样本的分段为 `unknown`，缺失指标不补零 |

默认客户页面只调用此目录与本人参考素材接口。下述 `/v1/models`、`/v1/quotes`、生成、订单及客户账务接口仍用于独立本机联调，未启用真实付费。

## 平台模型售价

`GET /control/pricing` 使用运营凭证。返回 `models[]`，含 `id`、`name`、`media`、各渠道观测到及已配置的 `resolutions`、当前客户可见的 `customer_resolutions`（为空时省略）、`version`、`updated_at`（已保存时）及 `rates[]`。首次保存前版本为 0。客户凭证无管理权限。

`POST /control/pricing` 按平台模型全量替换，需带读取时的版本。以下仅为请求格式示例。

```json
{"model":"seedance-2.6","version":0,"rates":[
  {"resolution":"*","billing":"per_second","unit_mu":500000},
  {"resolution":"1080P","billing":"per_video","unit_mu":8000000}
]}
```

- `unit_mu` 必填，使用人民币微元整数，1 元等于 1,000,000 微元。单价范围为 0 到 1,000,000 元。视频可选 `per_video`、`per_second`，图片可选 `per_image`。秒数取请求生成的输出时长，按条和按张的单次预估数量为 1。
- 分辨率忽略大小写，每档一条。具体规格覆盖 `*` 通用价及其单位。通用价适用于当前和后续出现的规格。缺少适用规则即未定价，零价须明确写入。`rates: []` 代表撤下所有售价，省略或传 null 均返回 400。
- 保存返回该模型的新版本、更新时间、规则及规则中涉及的具体规格。操作不依赖上游联网。要获取最新可选范围，请调用 GET。并发操作以版本号防覆盖，旧版本收到 409 `sale_version_conflict`，需重新读取。不同模型独立计版。
- `relay.model_sale_versions` 和 `relay.model_sale_rates` 以单个事务追加版本和完整明细。客户接口按一个数据库快照读取最新版本，价格库故障返回空售价及提示。客户不接收上游报价，不会按上游币种换算。售价仅供默认用户界面预估使用，未接入真实结算。

### 管理端采购比较

`GET /control/pricing` 同时返回运营专用的 `models[].offers[]`。每项包含渠道 `provider`、来源 `source`、大小写敏感的原生型号 `upstream_id`、读取时间 `observed_at`、可用状态、规格和 `prices[]`。账号价单列 `account_id`、`account_name`，若源提供正值换算参数则包含 `units_per_yuan`。不返回凭据、账号余额或上游报错详情。售价 POST 只写入售价，返回的空 `offers` 不代表渠道下架。

- 价格以十进制字符串 `amount` 返回。`currency` 可为 `bean`、`point`、`cny`。`unit` 可为 `request`、`second`、`unknown`。限定条件为 `resolution` 和可选 `seconds`。`kind` 的 `base` 表示基础价，`with_video` 表示含参考时的替换价，`reference_extra` 按参考秒数额外叠加，`total_seconds` 按生成与参考的总秒数计价。
- `GET /control/pricing/conversions` 返回 `version` 及字符串 `bean`、`point`，表示每人民币元可购的星创豆和 Pokoo 积分。初始版本为 0，两个空字符串表示未设置。`POST /control/pricing/conversions` 使用相同结构完整替换两个值。非空值必须是正数，最多 9 位整数和 6 位小数。成功返回新版本，版本冲突返回 409。只写 `relay.pricing_conversions`。
- 试算按适用报价累计整笔原币，人民币报价优先，积分采用账号提供的换算率或运营配置，换算后四舍五入到微元。缺少适用报价或换算率不计算毛利。所有采购字段及换算参数均不进入 `/v1/catalog`，毛利与毛利率仅在管理端前端即时计算。

## 素材

登记须使用 `Idempotency-Key`。客户通过返回的相对路径调用 PUT、GET 或 HEAD，必须携带同租户会话或具有 files 权限的 Key。`/objects` 仅供受约束的内部转存读取。

| 方法和路径 | 请求与结果 |
| --- | --- |
| `POST /v1/files` | 请求 `{"filename":"a.jpg","content_type":"image/jpeg","size_bytes":67083}`，201 返回 `file_id,method,url,headers,expires_at` |
| `PUT <url>` | 15 分钟内带上返回的 `headers`，请求体为文件二进制。200 空响应。由本机网关校验并写入存储 |
| `POST /v1/files/{id}/complete` | 空请求体，验证成功返回 ready 文件，重复完成返回同一个文件 |
| `GET /v1/files/{id}` | 查看输入文件状态，ready 时返回新的下载地址 |
| `GET /v1/files` | 最近 100 个未到期、已就绪的输入文件 |
| `GET / HEAD <签名下载地址>` | GET 签名有效期 1 小时，支持 HEAD 和 Range。签名只允许对应方法，HEAD 沿用 GET |

单文件 128 MiB 以内。允许 JPEG、PNG、WebP、GIF、MP4、WebM、QuickTime、MP3、M4A、WAV、Ogg、FLAC 等可识别、可解码类型。音视频文件探测时长不超过 300 秒，引用时另限单段视频 15 秒。已验真的类型、字节数和毫秒时长以服务端实测为准。不得直接传第三方 URL。文件校验通过后 `pending → uploading → verifying → ready`。中断后先查询，若已 verifying 可直接 complete。并发写入或已封存返回 409，不覆盖原件。

## 历史实验协议

下列生成、报价及本地联调示例只适用于独立实验服务。门户内无法使用实验凭据或样例合同。

## 一次视频调用

在项目根执行。下面的脚本读取本机客户密钥，不打印密钥或带签名的地址。只能访问模拟环境。它会创建一笔测试订单并保存样片。

```sh
python3 - <<'PY'
import sys
sys.path.insert(0, 'scripts')
from check import call, request, uid, wait, root, upload, u
assert call('/healthz')['mode']=='mock'
ref=upload(root/'backend/testdata/3.jpg','image/jpeg')
body=request('seedance-2.6',16,'黄昏时分，镜头掠过沙丘。',[ref])
quote=call('/v1/quotes',body)
print(quote)
body['max_charge_mu']=quote['authorized_mu']
key=uid()
task=call('/v1/videos',body,key)
print(task['id'])
result=wait(task)
if result['status']=='succeeded':
    with u.urlopen(result['outputs'][0]['url'],timeout=45) as response:
        (root/'.run'/('result-'+task['id']+'.mp4')).write_bytes(response.read())
print(result['status'],result['charged_mu'],result['released_mu'])
PY
```

## 报价和生成

`GET /v1/models` 返回可用规格、`available`、`max_images/max_videos/max_audios`、`aspect_ratios`、`resolutions`、`min_duration/max_duration`、`billing`、`unit_mu` 等。缺省画幅为视频 16:9、图片 1:1。

`POST /v1/quotes` 接收与生成相同的模型参数，不冻结。下例为提交视频的 JSON，报价时省略 `max_charge_mu`。若没有参考素材，`references` 使用空数组即可。

```json
{
  "model":"seedance-2.6",
  "prompt":"黄昏时分，镜头掠过沙丘。",
  "duration":16,
  "aspect_ratio":"16:9",
  "resolution":"720p",
  "route_class":"standard",
  "references":[
    {"type":"image","role":"reference_image","file_id":"替换为已就绪的图片 UUID"}
  ],
  "max_charge_mu":8000000
}
```

- 视频 `POST /v1/videos`。时长为整数秒。素材按数组顺序绑定，类型为 `image/video/audio`，用途为对应的 `reference_image/reference_video/reference_audio`。可混合上传。提示词为 1–4000 个字符。
- 图片 `POST /v1/images/generations`。将上例改为 `model=gpt-image-2.6`、`resolution=1k`，去掉 `duration`，使用 `count=1`。只允许图片参考，最高授权额取本次报价。
- 报价返回 `authorized_mu,unit_mu,output_mu,input_mu,input_ms,aspect_ratio`。生成建议携带 `max_charge_mu=authorized_mu`。超出最高授权返回 409，未受理的请求可在重新确认价格后再发起。若已受理，重复请求只能沿用原价和参数。
- 受理返回 202、`Location` 和任务对象。`GET /v1/tasks/{id}` 或 `GET /v1/videos/{id}` 可查单，建议间隔 2 秒。`GET /v1/tasks` 返回最近 100 单。`GET /v1/videos/{id}/content` 成功时 302 到私有签名地址，无产物时返回 409。

### 状态与扣费

| status | 行为 |
| --- | --- |
| queued | 已冻结，等待调度 |
| processing | 上游处理中，查询原任务 |
| confirming | 提交或回执有疑问，继续查证。不要换请求号重发 |
| transferring | 转存和验真，尚未扣客户款 |
| succeeded | 读取 `outputs[].url`、`content_type` 和 `file_id`。链接过期可重新查单，文件到期后不再签发 |
| failed / canceled | 终态。查 `failure.code` 和 `released_mu`，检查解冻金额 |

`POST /v1/tasks/{id}/cancel` 提交取消意愿。未派发可直接取消，已消费许可的任务仅记录意愿，仍可能成功并结算。转存中及已成功、已失败返回 409。

`authorized_mu` 为原冻结上限，`held_mu` 为当前占用，`charged_mu` 为已收，`released_mu` 为解冻金额，`refunded_mu` 为售后退款。`GET /v1/balance` 查询可用及在途冻结，`GET /v1/usage?after_seq=0` 按流水递增读取扣款和退款，每页最多 100 笔。后续传上一页最后一条的 `seq` 字符串。

## 运营

| 方法和路径 | 内容 |
| --- | --- |
| `GET /control/overview` | `channel` 含并发、预算和冷却，`models` 含每 10 分钟一格的近 2 小时表现。`poll_history` 为 15 分钟内每隔 5 秒统计的前一分钟已落库查单回执。`stats` 为累计汇总，`orders` 为最近 100 笔 |
| `POST /control/quote` | 只试算采购。传 `{"platform":"seedance-2.5","duration":10,"video_ms":[2100,3200]}`，返回按 `cap_mu` 升序排列的 `model,amount,tier,unit,input_basis` 等，不占用资金或并发 |
| `POST /control/channel` | `{"enabled":false}` 暂停或 `{"enabled":true}` 恢复。暂停期间接受原键查询和重放，继续完成已受理上游单 |
| `POST /control/sync` | 空请求体，重读本地模拟渠道目录，比较审核快照 |
| `POST /control/reconcile` | `{"attempt_id":"派发 UUID","debit":"10","refund":"1","revision":2,"source":"test-receipt-2"}`。只核对终态派发，每次提交累计扣豆与退豆，保留最多六位小数。相同修订重放无副作用，改值或跳号冲突，退豆不能超过扣豆 |

业务错误通常为 `{"error":{"code":"...","message":"..."}}`。400 表示 JSON 或游标格式错误，401 表示认证失败，402 表示余额不足，403 表示来源或签名拒绝，404 表示找不到资源，409 表示幂等、状态或价格冲突，422 表示参数或素材无效，429 表示积压，502/503 表示存储、渠道或服务暂不可用。网络中断、超时及 5xx 的生成请求需以原键原参数核查，避免重复下单。

[隔离双副本实验](bench.md)中的根地址为 `http://127.0.0.1:8910`，HTTP 路径与单机相同。使用压测专属凭证，禁止跨环境复用对象签名。
