# 映流 Relay · 已实现接口

星创与 Pokoo 共用的本地演示地址为 `http://127.0.0.1:10510`。视频 ID 仅有 `seedance-2.6`、`seedance-2.5` 和 `happywan`。新任务不使用供应商前缀，旧任务重试沿用原参数与原幂等键。`GET /control/overview` 返回 `dispatch_policy`、`channel`、`pokoo_channel` 和与统一产品映射的 `pokoo_models`。`POST /control/quote` 可返回多个含 `channel_code`、`currency` 和 `cap_mu` 的采购选项。`GET /control/pokoo/availability` 展示公开快照和本地审批状态。见 [统一销售和渠道筛选规则](unified.md)。

默认本机根地址 `http://127.0.0.1:8810`。`GET /healthz` 公开，返回 `status`、`mode=mock` 、`service=api` 和 `storage`。同源页面访问 `/` 与 `/admin/` 后分别获得 HttpOnly 会话。服务端调用时传 `Authorization: Bearer <密钥>`，客户使用 `RELAY_API_KEY`，运营使用 `RELAY_ADMIN_KEY`。两组接口不互认。签名对象地址自身可授权，不附带这两个密钥。

JSON 请求必须使用已定义字段，枚举区分大小写，正文限制 1 MiB。金额后缀 `_mu` 表示人民币微元，每元 1,000,000 微元。星创豆的金额使用十进制。列表容器为 `{"data":[]}`。文件登记和生成必须提供 `Idempotency-Key`，仅允许字母、数字及 `._:-` 共 1–128 字符。重试必须复用原键和完整请求。不同业务订单用不同键。

## 进程拆分后的兼容性

调用方仍使用 8810。客户订单接口由 API 处理，`/control/*`、`/admin/*` 由运营进程处理，`/v1/files`、其子路径及 `/objects/*` 由转存进程处理。目的服务独立核验会话或签名。进程暂不可达时，同源入口返回 503 和 `service_unavailable`，流已开始时遇到中断应重新获取链接或按 Range 续传。单一 `/healthz` 只代表所属进程存活，整体检查用 `python3 scripts/services.py status`。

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

## 素材

| 方法和路径 | 请求与结果 |
| --- | --- |
| `POST /v1/files` | 请求 `{"filename":"a.jpg","content_type":"image/jpeg","size_bytes":67083}`，201 返回 `file_id,method,url,headers,expires_at` |
| `PUT <url>` | 15 分钟内带上返回的 `headers`，请求体为文件二进制。200 空响应。由本机网关校验并写入存储 |
| `POST /v1/files/{id}/complete` | 空请求体，验证成功返回 ready 文件，重复完成返回同一个文件 |
| `GET /v1/files/{id}` | 查看输入文件状态，ready 时返回新的下载地址 |
| `GET /v1/files` | 最近 100 个未到期、已就绪的输入文件 |
| `GET / HEAD <签名下载地址>` | GET 签名有效期 1 小时，支持 HEAD 和 Range。签名只允许对应方法，HEAD 沿用 GET |

单文件 128 MiB 以内。允许 JPEG、PNG、WebP、GIF、MP4、WebM、QuickTime、MP3、M4A、WAV、Ogg、FLAC 等可识别、可解码类型。音视频文件探测时长不超过 300 秒，引用时另限单段视频 15 秒。已验真的类型、字节数和毫秒时长以服务端实测为准。不得直接传第三方 URL。文件校验通过后 `pending → uploading → verifying → ready`。中断后先查询，若已 verifying 可直接 complete。并发写入或已封存返回 409，不覆盖原件。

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
