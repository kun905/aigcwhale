# AI Whale 启动器图片接口

适用于已配对的启动器设备。普通 API 用户继续使用[原异步图片接口](ASYNC_IMAGE_TASKS.md)。启动器在本机后台运行任务，网关在同一个 HTTP 请求内返回一张图片。用户可以通过本机助手查看进度和文件。服务器没有可供重新下载的设备图片副本。

## 开通条件

- 迁移 `254_whale_launcher_images.sql` 给设备增加可空的图片密钥引用、开关和授权版本。旧设备默认关闭。迁移 `255_whale_launcher_image_requests.sql` 新增独立请求登记表，登记归属、请求号、摘要、任务号和创建时间。
- `launcher_image.group_id` 默认为 0，`launcher_image.models` 默认为空。可用同名大写环境变量 `LAUNCHER_IMAGE_GROUP_ID`、`LAUNCHER_IMAGE_MODELS` 覆盖。两项均需配置。仅使用用户有权绑定、允许生图且启用的 OpenAI 标准余额分组。不能选择对话分组 3、6、25。
- 模型按逗号分隔，只支持 `gpt-image-2`、`gpt-image-2.5-sunburst`、`gpt-image-2.5-flare`、`gpt-image-2.6-sunburst`、`gpt-image-2.6-flare` 的子集。只配置已核实路由和价格的模型。空项、未知名称或通配符会关闭该能力。设备不能指定分组、上游或费率。升级时先更新网关再加入 2.6。保留旧版自动选择顺序时将 `gpt-image-2` 排在第一位，新版客户端自行按版本降序优选 Sunburst。
- 需要 PostgreSQL 请求登记。设备直存不依赖异步任务缓存和对象存储开关，无须配置图片存储桶或下载域名。网关原有的认证、余额、并发控制与安全审核仍需正常运行。状态接口检查组件装配，登记数据库写入失败时停止执行。
- 设备撤销会同时停用两把密钥。暂停网页密钥会暂时阻止访问，恢复后仍在有效期内的凭证可能继续使用。要废止旧图片授权，调用设备关闭操作或撤销设备。已开始的请求仍可能完成和结算。
- 现有图片绑定不会随配置变更自动换组。更改组号前先处理仍在执行的任务和已有授权，避免正在执行的请求中断。不要删除请求登记来重试任务。

## 设备开放范围

所有已配对用户参与测试时，设置环境变量 `LAUNCHER_IMAGE_DEVICE_IDS=all-paired`。只接受这一完整值，不能与编号混填，也不能通过 YAML 开启全量。新电脑用自己的账号正常配对后即可查询，无需提交设备号。每台电脑仍须首次确认，查看状态不会创建图片密钥，也不会替用户开通。用户、设备会话、分组资格、余额和已撤销授权等检查保持有效。

先用已配对设备的会话调用 `GET /api/v1/launcher/status`，从 `data.device_id` 取得该设备编号。它来自设备的对话密钥记录，不使用用户编号、图片密钥编号、图片分组编号或客户端自报标识。设备重新配对后需重新核实编号。

只开放一台设备时可设置 `LAUNCHER_IMAGE_DEVICE_IDS="9"`。多设备用英文逗号分隔，例如 `LAUNCHER_IMAGE_DEVICE_IDS="9,12"`。YAML 对应 `launcher_image.device_ids`，值必须为带引号的字符串。示例编号仅用于说明格式。灰度期间应在启用图片组和模型前先配置名单，核实所有实例已载入相同的新配置。

- 未配置、空字符串、空白、YAML 空值、数组和数字均拒绝所有设备。环境变量优先于文件，即使值为空。配置示例保留 `device_ids: ""`，初始不放行任何设备。
- 指定名单时只接受正十进制整数，最大值为 9223372036854775807。允许编号两侧有空白。重复、前导零、正负号、通配符、溢出、空项或任何一个错误都会使整份名单失效。设备生图停用，文字对话和普通 API 不受影响。
- 名单外且从未开启或已经关闭的设备不返回 `data.image`。已开启后移出名单的设备仅返回 `enabled=true` 和不可用的能力标志，仍能主动关闭。组名、模型及可用操作不再公开。开启与取令牌均被拒绝，移除前签发的图片令牌也无法提交新任务。
- 名单变更在网关载入新配置后生效。已经开始的请求可能继续结算。移出名单不会删除设备、用量或密钥。若要永久废止原有令牌，在重新放行前关闭该设备生图或撤销设备。紧急停止灰度时显式设置空值，避免回退读取 YAML 中的其他配置。

## 设备接口

使用已有设备会话作为 Bearer 凭证，只发往已信任的网关。以下三个接口返回站点标准响应，读取 `data`。不将设备会话交给模型或图片上游。

| 操作 | 接口 | 约定 |
| --- | --- | --- |
| 查询 | `GET /api/v1/launcher/status` | 读取 `data.image`。缺失时按未开放处理。刷新状态不会创建密钥 |
| 开关 | `POST /api/v1/launcher/image` | 只接受 JSON `{"enabled":true}` 或 `{"enabled":false}`。首次开启才分配，关闭再开沿用原密钥、用量和限额 |
| 续期 | `POST /api/v1/launcher/image-token` | 返回 `data.token`。最长 5 分钟，受设备到期时间约束。只在内存中使用 |

`available` 表示分组、模型和服务组件满足开通条件。`enabled` 表示本机已选择开启。提交前检查 `can_submit`。本地模式的 `can_poll` 恒为 `false`，表示没有远程任务查询。余额或图片额度用尽后不能签发新的图片凭证。最终资格由每次请求的鉴权、限额和结算逻辑决定。图片能力异常时保留对话会话。

可用时还会返回 `group_id`、`group_name`、`models`、`operations`、`billing` 和 `mode`。操作名为 `generate_image`、`edit_image`、`get_image_task`。其中 `get_image_task` 从本机读取进度。计费方式为 `balance`，提交方式为 `local`。对话与生图共用账户余额，使用独立密钥计量。启用时会禁用该设备的对话生图桥接。

## 图片直存接口

图片短期 Bearer 凭证 `awi1_` 只接受以下两个 POST 路径，不能用于对话、普通异步接口或服务器任务查询。设备会话、对话凭证和普通 API 密钥不能提交直存请求。每次新操作先在本机保存设备身份和一个非全零、小写标准 UUID，使用该 UUID 作为唯一的 `Idempotency-Key` 请求头。

| 请求 | 约束 |
| --- | --- |
| `POST /v1/images/generations/local` | JSON，最大 64 KiB |
| `POST /v1/images/edits/local` | multipart/form-data，额外提供一个名为 `image` 的图片文件。PNG、JPEG、WebP，最多 12 MiB，单边不超过 8192 像素，总像素不超过 16,777,216。请求体上限为 12 MiB 加 64 KiB |

两类提交均要求清单中的 `model` 以及 1 至 4000 个字符的非空白 `prompt`。选填 `size` 支持 `auto`、`1024x1024`、`1536x1024`、`1024x1536`。选填 `n` 只能为 1。拒绝多图、远程引用、`response_format`、额外字段、重复字段、流式及查询参数。

1. 网关先校验请求、登记请求号，再进入同步 Images 处理流程。保留用户与上游账号并发限制、内容审核、余额复核和在途预留。设备不传格式覆盖参数。仅在第三方兼容 API 密钥通道上，设备请求和实际模型均为 `gpt-image-2` 时，网关在首次生成或编辑请求中指定 `response_format=b64_json`。不改变官方端点、OAuth 和普通 API 请求。格式不兼容时不通过重新生图获取结果。
2. 成功时收到 HTTP 200，响应为 `{"data":[{"b64_json":"…"}]}`，只含一张图，限制与参考图相同。网关接受单项 `b64_json`、`base64`、`image_base64` 及内联图片 data URI，包括 `url` 中的 data URI。优先采用内联图片。上游仅返回一条结果链接且已有待结算回调时，可在原操作内读取该图片一次。所有图片均须通过格式、尺寸、单帧和完整解码检查后才提交用量。若 HTTP 200 中的结果无法交付，返回 502 和 `image_delivery_rejected`，不提交设备用量，保留原登记。供应商仍可能向网关计费。普通 502、旧版 `image_response_error` 或客户端断线不能证明未结算。
3. 同一用户和图片密钥下，相同请求号再次提交返回 409 `IMAGE_REQUEST_REPLAY`，更改参数后重用请求号返回 409 `IMAGE_REQUEST_CONFLICT`。两种情况都不会再次执行。请求登记持久保存，独立于本机图片是否存在。
4. 网关校验通过后，断线、进程退出、本机写入失败或超时仍可能发生在结算之后。遇到结果未知，先检查本机任务和用量，禁止自动换请求号重投。只有用户确认发起新操作才使用新的请求号，已丢失的图片无法从设备接口找回。排查网关拒绝的结果时，查找 `launcher.image.delivery_rejected` 的固定原因码、内部状态码和响应字节计数，无需保存响应正文。
5. 网关只在内存中处理图片，不将参考图、成品图或下载地址写入任务缓存、对象存储和请求登记表。直存路由关闭运维错误正文采集，安全审核保留判定和归属，审计事件不保存提示词预览和全文。若站点配置了异步提示词审核，审核队列仍按既有策略临时处理提示词文本。上游服务自身的数据保留规则另行核实。

## 仅链接的上游结果

- 只处理启动器直存通道已通过请求校验的一张上游结果。禁止接收用户指定的下载地址。多图、重复字段、损坏的内联结果及非 200 响应均不触发下载，不会多发生成或编辑请求。
- 仅接受 HTTPS 域名和 443 端口，遵守已启用的站点上游域名允许列表，解析后只向核验过的公网地址建立 TLS 连接。独立 GET 不携带账号、设备、代理凭据或 Cookie，不跟随重定向，不接受压缩或分段响应。端到端限时 45 秒，原图上限 12 MiB，每进程并发上限 4。
- 不把签名链接、额外字段、下载错误或上游响应头传给设备或写入日志。链接交付成功记录固定事件 `launcher.image.link_delivered`，失败记录固定原因码。图片只在内存中传递。

## 上线前核对

仅对上述两个精确路径调整反代。检查所有转发层及接入端，不记录授权头、请求和响应正文。HTTP 请求和响应都需关闭磁盘缓冲及缓存，禁用自动转发重试。以下为 Nginx 对应 location 内的配置要点，按站点实际并发、上游排队时间和客户端超时调整。

```nginx
proxy_http_version 1.1;
proxy_request_buffering off;
proxy_buffering off;
proxy_cache off;
proxy_next_upstream off;
proxy_read_timeout 1200s;
proxy_send_timeout 1200s;
client_max_body_size 13m;
```

- 默认网关 `gateway.request_body_read_timeout_seconds` 和 `gateway.downstream_write_timeout_seconds` 各为 120 秒，作用于单次读写。服务器没有覆盖整个请求的 `http.Server.WriteTimeout`。网关校验完成后才向本机返回结果，等待期间下游可能没有数据。
- 图片上游单次执行的超时按 `gateway.image_stream_data_interval_timeout` 计算，默认 900 秒。排队和上游切换可能增加总时间。核对客户端、反代及上游头部超时设置，安排长任务断线和重复提交演练。
- 网关在分组中间件读取请求前执行大小限制，复用请求内存预算。另按机器内存核查 `gateway.image_concurrency`，该全局图片并发上限默认关闭。生产上线前须在隔离环境实测模型路由、并发峰值、断线后的用量结算和反代缓冲行为。

## 本地验证

在 `backend/` 运行 `go test -tags unit -count=1 -run '^TestLauncher|^TestAsyncImage|^TestImageTask|^TestGatewayRoutesAsyncImages' ./internal/config ./internal/service ./internal/handler ./internal/repository ./internal/server/routes ./internal/securityaudit`。数据库测试默认跳过。启用时使用全新、仅监听回环地址的临时 PostgreSQL，端口 57483、测试角色 `whale_test`，并设置 `WHALE_TEST_LOOPBACK=1`。各用例在临时实例内创建独立测试数据库。不要指向现有业务数据库。
