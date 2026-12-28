# AI Whale 启动器视频接入

配套 Windows v0.7.0-beta.1。只支持文生视频。视频的分组和设备名单均默认关闭。v0.6.0 无需升级后端即可继续使用现有功能。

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

报价请求为 `application/json`，限 4,096 字节。请求编号为随机 32 位小写十六进制值，放在唯一的 `Idempotency-Key` 请求头。估价时不发提示词。

~~~json
{"model":"rh-seedance-2.0-mini","duration":4,"resolution":"480p","ratio":"16:9","generate_audio":false,"request_sha256":""}
~~~

正式创建前先序列化完整正文。对将发送的 UTF-8 字节计算 SHA-256，将 64 位小写十六进制摘要写入报价的 `request_sha256`。不要在取得报价后重新序列化。确认窗口展示同一条正文的参数、原始提示词、设备、预估和余额。授权最长 5 分钟且不超过设备授权有效期。服务器会再次核对用途、设备、授权版本、用户、密钥、分组、倍率、金额、请求编号、正文摘要及展示参数。仅凭一份报价不能证明设备持有人已经点击确认，交互确认由本机启动器执行。

示例任务正文限 32,768 字节。只收一条纯文本内容，最多 2,000 字符。未知字段、重复字段、参考图片、视频、回调地址和自定义路径均不在本版范围。

~~~json
{"model":"rh-seedance-2.0-mini","duration":4,"resolution":"480p","ratio":"16:9","generate_audio":false,"content":[{"type":"text","text":"日出时，平静海面泛起微光。"}]}
~~~

现有七种模型为 `rh-seedance-2.0-mini`、`rh-seedance-2.0-fast`、`rh-seedance-2.0`、`rh-seedance-2.5-flash`、`rh-seedance-2.5`、`rh-seedance-2.6-flash` 和 `rh-seedance-2.6`。可选 4–15 秒，480p 或 720p，2.6 标准版仅限 720p。最终选择受实际分组许可约束。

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
