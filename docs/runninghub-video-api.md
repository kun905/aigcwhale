# RunningHub 海外视频 API

本文适用于 sub2api 中的 RunningHub 视频分组。仅供符合上游服务地区和授权范围的海外用户使用。分组本身不进行 IP 地区判定。建议从专属组小范围开放，确认客户资格后分配权限。本文描述本地实现，不代表已发布。

## 管理员配置

1. 在分组管理中新建 **OpenAI → 标准余额分组**，建议命名为「海外视频」。点击 **RunningHub 海外视频分组**。保留需要的模型，至少选一个。不要加入其他模型或通配符。媒体权限沿用「允许当前分组生图」，视频 Key 的访问范围另有限制。关闭仅 OAuth 及隐私状态筛选。
2. 设置正数「费率倍数」。**站内扣费 = RunningHub 实际美元费用 × 7 × 提交时的分组倍率**。站内 `$1` 代表人民币 1 元，每 1 美元固定换算为 7 个站内余额单位。例如上游收 0.20 美元，分组倍率为 1.5，实际扣费为 `0.20 × 7 × 1.5 = 2.10` 个站内余额单位。分组倍率只填 1.5，无需再乘 7。视频按秒定价、个人倍率、峰值倍率和账号成本倍率都不参与。
3. 新增独立 OpenAI API Key 类型账号，只关联该分组。Base URL 填 `https://www.runninghub.ai/openapi/v2`，使用 sub2api 专用的 RunningHub 国际站企业级共享密钥，只启用 **Seedance (Ark)** 端点能力。无需模型映射。账号并发和用户并发须大于 0。若启用了服务器上游域名白名单，需允许 `www.runninghub.ai`。不要复用其他站点的密钥。普通 OpenAI 文本连通性测试不能验证视频接口。
4. 本版本支持按余额付费。账号的总、日、周额度及 Key 额度和窗口限额保持未设置，用户不要配置 OpenAI 平台日、周、月消费限额。发现不支持的限额时，网关会拒绝新任务。IP 规则、过期时间、用户与账号并发仍适用。
5. 专属组需先给用户授权。用户在 **API 密钥 → 创建 → OpenAI** 选择刚建的组，保留额度为空、速率限制关闭即可。更换分组、禁用或删除 Key 前先取回在途结果。任务绑定提交时的用户、Key、分组和上游账号。

## 模型清单

| 用户提交的模型名 | 国际站对应模型 | 开放分辨率 |
|---|---|---|
| `rh-seedance-2.0-mini` | [2.0 Mini](https://www.runninghub.ai/runninghub-api-doc-en/api-494859278) | 480p、720p |
| `rh-seedance-2.0-fast` | [2.0 Fast](https://www.runninghub.ai/runninghub-api-doc-en/api-448184405) | 480p、720p |
| `rh-seedance-2.0` | [2.0 标准](https://www.runninghub.ai/runninghub-api-doc-en/api-448184404) | 480p、720p |
| `rh-seedance-2.5-flash` | [2.5 Flash](https://www.runninghub.ai/zh-cn/call-api/api-detail/2134110200000200020) | 480p、720p |
| `rh-seedance-2.5` | [2.5 标准](https://www.runninghub.ai/runninghub-api-doc-en/api-498749512) | 480p、720p |
| `rh-seedance-2.6-flash` | [2.6 Flash](https://www.runninghub.ai/zh-cn/call-api/api-detail/2133530600884740098) | 480p、720p |
| `rh-seedance-2.6` | [2.6 标准](https://www.runninghub.ai/zh-cn/call-api/api-detail/2133530654659911681) | 720p |

## 调用方法

以下示例在发布并完成配置后使用。请在客户端安全加载自己的 sub2api 视频密钥到环境变量 `SUB2API_KEY`。PowerShell 7 示例中第一个请求只列模型，第二个请求会创建付费任务，第三个请求只读本地进度。请勿将上游密钥分发给客户。

```powershell
$base = 'https://sub.aigcwhale.top'
$auth = @{Authorization = "Bearer $env:SUB2API_KEY"}
Invoke-RestMethod -Headers $auth -Uri "$base/v1/models"
```

```powershell
$path = "$base/api/v3/contents/generations/tasks"
$headers = $auth.Clone()
$headers['Idempotency-Key'] = [guid]::NewGuid().ToString()
$body = @{
  model = 'rh-seedance-2.0-mini'
  content = @(@{type='text'; text='A red ball rolls slowly across a white table.'})
  duration = 4
  resolution = '480p'
  ratio = '16:9'
  generate_audio = $false
} | ConvertTo-Json -Depth 8 -Compress
$task = Invoke-RestMethod -Method Post -Uri $path -Headers $headers -ContentType 'application/json' -Body $body
$task.id
$task.hold_balance
```

```powershell
$status = Invoke-RestMethod -Uri "$path/$($task.id)" -Headers $auth
$status.status
if ($status.status -eq 'succeeded') {
  $status.usage.cost_balance
  if ($status.content.video_url) {
    Invoke-WebRequest -Uri $status.content.video_url -OutFile "$($task.id).mp4"
  }
}
```

- 采用 Ark 异步视频协议的子集。创建用 `POST /api/v3/contents/generations/tasks`，查询用 `GET /api/v3/contents/generations/tasks/{id}`。支持前缀 `/v3`、`/v1` 或不加前缀。普通聊天、Responses、图片、取消视频任务接口不开放。
- 每次新创作使用不同的 `Idempotency-Key`，建议 UUID。若提交后断网，重试必须沿用同一 Key、同一幂等值和完全相同的请求正文，不能重新执行生成 UUID 的语句。相同幂等值配不同正文返回 409。省略幂等头会按新任务处理。
- `duration` 取 4 到 15 的整数，默认 4。分辨率默认 480p，2.6 标准默认 720p。可传 `ratio`、`seed`、`generate_audio`。不支持智能时长、回调地址或客户端传入扣费金额。
- `content` 至少含一段文本。图片作为首帧使用 `{"type":"image_url","role":"first_frame","image_url":{"url":"https://example.org/first.png"}}`，可再传一张 `last_frame`。参考模式使用 `reference_image`、`reference_video`、`reference_audio`，对应 `image_url`、`video_url`、`audio_url`。两种模式不能混搭。请使用经授权且上游能访问的素材链接，推荐 HTTPS。不会代用户上传本地文件。
- 每 10 到 30 秒查询一次。排队或运行期间返回冻结额 `hold_balance`。成功后返回 `content.video_url` 和实扣额 `usage.cost_balance`。视频由上游托管，本服务最多展示 24 小时，请立即下载。不要记录或公开签名链接。
- 接口中的 `hold_usd` 和 `usage.cost_usd` 分别为上述两个金额的兼容别名，单位均为站内余额。客户端请直接使用新字段，无需再次换算。
- `failed` 表示明确失败，已退回冻结额。`review` 表示待核对，不要重发。错误码为 `insufficient_settlement_balance` 时及时补足余额，首次成功后的 24 小时内系统会自动重试结算。其余情况请向管理员提供本地任务号。

## 结算与运维

- 预冻结额按估算美元费用 × 7 × 分组倍率计算。当前 2.0 Mini、Fast、标准分别按每秒 0.05、0.08、0.10 美元估算，720p 暂按两倍预留，含视频参考额外预留 15 秒。2.5 和 2.6 暂按每秒 0.50 美元估算，含视频参考额外预留 30 秒。以 1.5 倍、4 秒且无视频参考为例，480p Mini 冻结 2.10 个站内余额单位，2.5 和 2.6 均冻结 21 个单位。
- 最终按 [RunningHub V2 查单](https://www.runninghub.ai/runninghub-api-doc-en/api-425767807) 的 `usage.thirdPartyConsumeMoney` 正数美元金额 × 提交时的换算率 × 分组倍率结算，多退少补。费用缺失、点数计费、显式非美元、缺少 MP4 或状态未知均不猜价。不会自动重发付费请求。部署前须以专用密钥分型号检查账单与实际字段，尤其注意 Token 版本。
- 服务启动时执行 `256_rh_video_tasks.sql` 和 `257_rh_video_balance_rate.sql`。后者新增 `balance_per_usd`，旧任务保留原换算率 1，历史账单不追扣，新任务记录换算率 7。数据库 `rh_video_tasks.cost_usd` 保留上游美元原值，`hold_usd`、`total_cost`、`actual_cost` 分别记录站内冻结额、换算后的成本和最终实扣额。
- 后台从 PostgreSQL 领取到期任务。客户端关闭、Redis 过期或服务重启不会撤销已提交任务。上游已受理但响应丢失时，应核实上游账单，不能单凭超时自动退款。
- 待核对任务占用冻结余额和任务并发。管理员可按下方只读查询核对，不包含签名地址、提示词或密钥。没有专用人工对账页面，人工调账必须另行确认。
- 回退前先停新单，同时保留原组和上游账号供查单，等在途任务结清后再切换镜像。旧版服务不会认领新表内任务，不能直接删表。

```sql
SELECT id, status, error_code, account_id, upstream_id, hold_usd, cost_usd,
       balance_per_usd, rate_multiplier, total_cost, actual_cost, created_at, updated_at
FROM rh_video_tasks
WHERE status IN ('submitting', 'running', 'review')
ORDER BY created_at;
```
