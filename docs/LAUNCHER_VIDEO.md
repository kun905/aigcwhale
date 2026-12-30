# AI Whale 启动器视频接入

Windows v0.7.0 支持文生视频，v0.8.0 增加首尾帧和参考链接，v0.9.0 增加用户确认后的本地素材临时上传。视频分组、设备名单和本地上传均默认关闭。

## 设备范围与开关

- 迁移 `backend/migrations/258_whale_launcher_video.sql` 为 `whale_launcher_devices` 增加 `video_api_key_id`、`video_enabled`、`video_epoch`。已有设备默认关闭。继续使用现有 `rh_video_tasks` 账本及异步结算，不新设另一套钱包。
- `LAUNCHER_VIDEO_GROUP_ID` 默认为 0。小范围试用时应复核目标视频组的 ID 和模型，避免把管理员专属组用于普通用户。客户端不能选择分组。仅接受活跃、可绑定、正倍率的标准余额分组，模型白名单必须全部为受支持的 Seedance 型号，且网关的媒体开关已开启。
- `LAUNCHER_VIDEO_DEVICE_IDS` 默认空。试用时仅填已同意测试的设备编号，即配对状态的 `device_id`，多个正整数用英文逗号分隔。重复或格式错误会关闭准入。全量开放需要单独批准并在环境变量中显式设置 `all-paired`。列入名单只开放入口，创建视频专用计费身份仍需用户主动开启。
- 视频、图片和对话使用不同的设备计费身份，共用站内可用余额。设备主密钥、图片密钥及视频密钥均不得以原值返回网页或 MCP。用户撤销设备时同时停用三者。主动关闭视频会更新授权版本，阻止新提交并保留查询原单的能力。已受理的任务继续处理和结算。
- 若仅暂停新任务，先清空视频设备名单，保留原分组、专用密钥与结算服务，以便已授权用户查询和下载。直至所有在途、需补款、待核对及仍可下载的任务妥善处理后，再决定是否关闭分组配置。不要删除键、任务或回滚数据库来代替暂停入口。

## HTTP 契约

启动器接口使用设备会话，响应为 `{code: 0, data: …}`。视频任务接口只接收单次提交用途或只读用途的短期凭证，成功时直接返回任务。所有受保护请求通过 HTTPS、Authorization Bearer 发送。严禁在日志里输出会话、凭证、提示词和成片下载链接。

| 路由 | 作用 |
| --- | --- |
| `GET /api/v1/launcher/status` | 可能包含 `video`，含 `mode=text-v1`、`group_id`、`models`、`available`、`enabled`、`can_submit`、`can_poll`。未开放且没有历史绑定时通常省略。 |
| `POST /api/v1/launcher/video` | 只收 `{"enabled":true}` 或 `{"enabled":false}`，切换后重新拉取状态。 |
| `POST /api/v1/launcher/video-quote` | 获取预计冻结金额、可用余额及回显参数。正式创建前带正文摘要，余额充足才返回限本单提交凭证。 |
| `POST /api/v1/launcher/video-token` | 只读凭证，仅用于下述 GET，不能创建或取消。 |
| `POST /api/v3/contents/generations/tasks` | 使用报价凭证、相同的 `Idempotency-Key` 及被确认的完整正文创建任务。 |
| `GET /api/v3/contents/generations/tasks/rhv_<uuid>` | 按任务编号查询。 |
| `GET /api/v3/contents/generations/tasks/rhv_request_<请求编号>` | 仅供启动器按原请求号查单，适用于未收到首次回执的情况。 |

报价请求为 `application/json`，限 32,768 字节。请求编号为随机 32 位小写十六进制值，放在唯一的 `Idempotency-Key` 请求头。估价时不发提示词。带参考素材的报价用 `quote` 替代提示词，保留原有参考素材及其顺序。

~~~json
{"model":"rh-seedance-2.0-mini","duration":4,"resolution":"480p","ratio":"16:9","generate_audio":false,"request_sha256":""}
~~~

正式创建前先序列化完整正文。对将发送的 UTF-8 字节计算 SHA-256，将 64 位小写十六进制摘要写入报价的 `request_sha256`。不要在取得报价后重新序列化。确认窗口展示同一条正文的参数、原始提示词、设备、预估和余额。授权最长 5 分钟且不超过设备授权有效期。服务器会再次核对用途、设备、授权版本、用户、密钥、分组、倍率、金额、请求编号、正文摘要及展示参数。仅凭一份报价不能证明设备持有人已经点击确认，交互确认由本机启动器执行。

任务正文限 32,768 字节。须含一条不超过 2,000 字符的提示词。首帧和尾帧分别使用 `first_frame` 与 `last_frame` 角色，尾帧依赖首帧。全能参考分别使用 `reference_image`、`reference_video` 与 `reference_audio`，不能与首尾帧混用。素材按类型放入 `image_url`、`video_url`、`audio_url` 的 `url` 字段。未知字段、重复字段、回调地址和本地路径会被拒绝。

~~~json
{"model":"rh-seedance-2.0-mini","duration":4,"resolution":"480p","ratio":"16:9","generate_audio":false,"content":[{"type":"text","text":"日出时，平静海面泛起微光。"}]}
~~~

现有七种模型为 `rh-seedance-2.0-mini`、`rh-seedance-2.0-fast`、`rh-seedance-2.0`、`rh-seedance-2.5-flash`、`rh-seedance-2.5`、`rh-seedance-2.6-flash` 和 `rh-seedance-2.6`。可选 4–15 秒，480p 或 720p，2.6 标准版仅限 720p。最终选择受实际分组许可约束。

## 启动器 v0.9.0 本地视频参考素材

### 服务范围

仅适用于 AI Whale 的视频设备授权。已绑定、可提交且在上传名单内的设备才能收到 `video.upload_mode`。原有 `reference_mode=url-v1`、文生视频、纯链接参考和查单保持兼容。未启用、目录不可用或上传方式未知时不提供本地上传能力。

| `LAUNCHER_VIDEO_UPLOAD_PROVIDER` | 启动器收到的模式 | 上传确认后的处理 |
|---|---|---|
| `local`（默认） | `local-v1` | 沿用本站临时文件，兼容 v0.9.0-beta.1。上传请求不带模式头。 |
| `runninghub` | `runninghub-v1` | v0.9.0-beta.2 起支持。上传请求必须带唯一的 `X-AIWhale-Upload-Mode: runninghub-v1`。先征得上传同意，再转交 RunningHub。 |

版本较旧的客户端没有官方上传确认界面。服务端拒绝缺少同意标识、模式不匹配或重复的请求头。上传失败不会改走其他账号、其他服务或本地托管。

### RunningHub 官方上传

1. 在启动器里确认上传后，即使只询价，原文件也会被发送给 RunningHub。Sub2API 核对设备、余额、分组和文件格式，以私有临时文件固定本次上传内容。转发前再次核对权限。
2. 只从当前视频组中选择可调度的海外 Seedance 账号，使用该账号已有的服务端凭据。以匿名文件名、固定 `file` 字段向 `https://www.runninghub.ai/openapi/v2/media/upload/binary` 发送 multipart 请求。禁止重定向，不附带本机路径、设备会话或提示词。
3. 核对上传响应状态、素材类型、字节数和 HTTPS `download_url`。立即删除本次临时文件，再次核对权限后才签发本站凭据。整个过程不需要保存原始链接到数据库。官方地址只保存在应用进程内，当前方案要求单实例。
4. 客户端用本站凭据询价并确认费用。服务端用原始请求正文验证报价签名、设备归属、素材类型和有效期。创建任务时只在发给模型的副本中替换首尾帧及全能参考地址。请求摘要和幂等校验一直使用原始正文，外部 HTTPS 素材维持原顺序和内容。
5. 取消、过期或应用重启会使对应的本站凭据失效。用户如果还需要引用已失效的素材，须重新确认上传。撤销本站凭据无法撤回已转交的原件。[官方上传说明](https://www.runninghub.cn/runninghub-api-doc-cn/api-425749007)标注链接有效期为一天，链接过期不代表官方已删除文件。已受理的任务按原编号查单，无需重新上传或提交。

本地上传试用单独配置 `LAUNCHER_VIDEO_UPLOAD_DEVICE_IDS`。例如，当前设备的 `device_id` 为 39 时只填 `39`，两台可填 `39,40`。必须是互不重复的正整数。名单为空、出现重复编号或任一项格式错误，整份名单关闭。仅环境变量精确值 `all` 可将上传范围扩展到所有原本具备视频提交权限的设备。配置文件的 `launcher_video.upload_device_ids` 仅接收带引号的数字列表字符串。保留原 `LAUNCHER_VIDEO_DEVICE_IDS` 不变，其全量值 `all-paired` 不适用于上传名单。

接收文件前、文件写入后发布链接前、使用本站素材报价和提交前均会核对上传范围。暂停试用可清空上传名单并重载服务，保留原目录和上传开关，使在途任务仍能取回已发放的素材，原设备也可回收未提交的素材。

服务端只收文件内容，无需文件名、提示词或本地路径。上传不计费。申请报价和实际提交仍分别验证每个本站素材的归属、类型和有效期，原有按单授权及计费确认流程继续生效。

| 请求 | 约定 |
|---|---|
| `POST /api/v1/launcher/video-upload?kind=image` | 设备 Bearer 凭据，原始 JPEG、PNG 或静态 WebP，最多 10 MiB |
| 同一路径，`kind=video` | MP4，有视频轨，最多 50 MiB |
| 同一路径，`kind=audio` | PCM 或浮点 WAV、MP3，最多 10 MiB |
| `GET` 或 `HEAD /api/v1/launcher/video-material?token=…` | 仅本地托管支持读取和 Range。官方模式签发的凭据始终返回 404，无跳转 |
| `DELETE` 同一素材地址 | 同账号同设备 Bearer 凭据，撤销本站凭据，回收本地托管文件 |

上传须提供准确的 Content-Length 与单一 Content-Type，依次支持 `image/jpeg`、`image/png`、`image/webp`、`video/mp4`、`audio/wav` 和 `audio/mpeg`，不支持 multipart、分块或内容压缩。服务端检查容器结构，不保证上游接受每种编码。

成功响应的 data 包含 `url`、`sha256` 和 `expires_at`（Unix 秒）。两种模式均使用固定 HTTPS 域名 `sub.aigcwhale.top` 下的 256 位随机令牌，有效期 30 分钟。凭据和上游地址均不得写日志或发到聊天里。仅本地托管的旧链接允许持有人在有效期内读取，服务端每分钟清理过期文件，重启时恢复未过期的本地文件并清理未完成写入。

### 上线前检查

1. 保持现有分组和设备授权。开启前核对唯一实例、专用目录与可用空间，无需数据库迁移。单实例最多占用 2 GiB、2048 个文件，单账号最多 512 MiB、128 个文件，单设备最多 256 MiB、64 个文件。并发写入最多 16 个，账号及设备每分钟分别限 120、60 次，另有入口 IP 限流。
2. 设置 `LAUNCHER_VIDEO_UPLOAD_DIR` 为受限的独立持久化目录，Linux 权限 0700，排除静态分发及备份。只有一个实例可以写入该目录。设置 `LAUNCHER_VIDEO_UPLOAD_ENABLED=true`。不要使用图片生成站的存储桶。
3. 切换官方上传时显式设置 `LAUNCHER_VIDEO_UPLOAD_PROVIDER=runninghub`，保持原有设备名单。HTTPS 代理须透传 `X-AIWhale-Upload-Mode`、请求类型、Content-Length、Range、授权和查询参数。上传体限制至少为 50 MiB，素材响应禁止缓存，禁止记录请求体、响应体及带查询参数的完整请求行。访问日志如需路径，只记录不含参数的路径。另核对代理错误日志、监控和追踪系统的脱敏。
4. 受控设备先检验上传、限时读取、取消及报价。回滚前暂停新请求并等待在途订单取完素材，确认目录清理完成后关闭上传。进程停机期间不会执行定时清理，恢复后需保留原目录配置供清理。

### 本地验证

在 backend 目录使用 Go 1.27.5。仅调用进程内 httptest，模拟分组和设备，无需服务器、数据库或付费账号。

```powershell
$env:AIWHALE_VIDEO_SAMPLE_DIR = (Resolve-Path '../../artifacts/omni-paid-20261230').Path
go test -mod=readonly -tags unit -count=1 -run 'TestLauncherMedia|TestLauncherVideo' ./internal/config ./internal/service ./internal/handler ./internal/server/routes
```

设置样例目录时会读取 dog.jpg、flower.mp4 和 bark2.wav，核对上传回执、原样读回、HEAD、Range、三种素材组合询价、提交凭据及回收。省略此变量时自动跳过样例测试，仍执行独立构造的格式、授权、限额、重启和过期测试。

## 结算与恢复

使用 `hold_balance` 显示预估冻结额，使用 `usage.cost_balance` 显示实扣。二者都是站内余额单位，预估不是消费上限。不要把兼容字段 `*_usd` 当作用户应付美元。实际结算沿用现有上游用量与分组计费。视频暂不支持独立的密钥额度、滚动限额或平台额度，存在不兼容限制时拒绝提交。如多个分组复用同一上游账号，并发额度也会共享。

服务在授权检查和冻结事务中核对设备状态。幂等记录按计费密钥与请求编号摘要隔离，查单再核对用户、密钥和分组。相同编号相同正文只受理一次，重复使用同一凭证无法提交另一份正文。收到不确定响应时客户端只能查询原任务，不得重新生成。

| 状态 | 客户端处理 |
| --- | --- |
| `queued` / `running` | 等待并按原编号查询。 |
| `succeeded` | 根据 `content.video_url` 下载。链接最多展示 24 小时。若返回 `video_expired`，提示链接已过期并保留费用。 |
| `failed` | 冻结已释放，显示失败。 |
| `review` | 若 `error.code=insufficient_settlement_balance`，提示及时补足余额，完成后 24 小时内重试结算。其他情况保留编号人工核对。 |

## 验证与部署

1. Go 单测覆盖配置、授权、报价与权限变化、请求大小、设备隔离和查单。仅在独立的临时 PostgreSQL 集群上启用 `WHALE_TEST_LOOPBACK=1`。测试助手固定访问 `127.0.0.1:57483` 的 `whale_test`，为每个用例创建临时数据库并重复运行迁移。不要复用已有数据库实例。
2. 从 `backend` 执行 `go test -mod=readonly -tags=unit -count=1 -run '^Test(RHVideo|Launcher|Seedance)' -skip '(Integration|Real|Live)' ./internal/config ./internal/service ./internal/handler ./internal/server/middleware ./internal/server/routes ./internal/repository`。普通环境不设置临时数据库开关，会跳过本地数据库用例。
3. 前端校验包含设备授权、单个和批量密钥编辑、登录、翻译完整性、类型检查和 Vite 构建。上线构建需使用同版前端和 `-tags embed`。Windows 配套源码的 `tests/video/go_transport.py` 可在本地对照真实接口验证回执丢失和只读恢复，具体步骤见启动器验收说明。
4. 部署前核对迁移编号、回滚镜像及备份。先保持关闭，检查旧版登录、对话和生图，之后只开放一台获准设备，先测询价和取消。确认渠道适用地区、内容政策、当前倍率和并发后，才可由用户确认一次真实提交。
