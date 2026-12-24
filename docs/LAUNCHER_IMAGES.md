# AI Whale 启动器图片接口

适用于已配对的启动器设备。普通 API 用户继续使用[原异步图片接口](ASYNC_IMAGE_TASKS.md)。设备只接受异步单图任务，不会因超时改用同步接口。

## 开通条件

- 迁移 `254_whale_launcher_images.sql` 给设备增加可空的图片密钥引用、开关和授权版本。旧设备默认关闭。迁移 `255_whale_launcher_image_requests.sql` 新增独立请求登记表，登记归属、请求号、摘要、任务号和创建时间。
- `launcher_image.group_id` 默认为 0，`launcher_image.models` 默认为空。可用同名大写环境变量 `LAUNCHER_IMAGE_GROUP_ID`、`LAUNCHER_IMAGE_MODELS` 覆盖。两项均需配置。仅使用用户有权绑定、允许生图且启用的 OpenAI 标准余额分组。不能选择对话分组 3、6、25。
- 模型按逗号分隔，只支持 `gpt-image-2`、`gpt-image-2.5-sunburst`、`gpt-image-2.5-flare` 的子集。只配置已核实路由和价格的模型。空项、未知名称或通配符会关闭该能力。设备不能指定分组、上游或费率。
- 需要 PostgreSQL 请求登记、Redis 任务存储和已启用的图片对象存储。状态接口检查组件装配及存储配置，不能替代真实上传、下载和结算验收。任务已经开始后关闭对象存储，图片转存会失败，可能已经计费。
- 设备撤销会同时停用两把密钥。暂停网页密钥会暂时阻止访问，恢复后仍在有效期内的凭证可能继续使用。要废止旧图片授权，调用设备关闭操作或撤销设备。已开始的请求仍可能完成和结算。
- 现有图片绑定不会随配置变更自动换组。更改组号前先处理仍在执行的任务和已有授权，避免中断查询。不要删除请求登记来重试任务。

## 设备接口

使用已有设备会话作为 Bearer 凭证，只发往已信任的网关。以下三个接口返回站点标准响应，读取 `data`。不将设备会话交给模型、图片上游或下载地址。

| 操作 | 接口 | 约定 |
| --- | --- | --- |
| 查询 | `GET /api/v1/launcher/status` | 读取 `data.image`。缺失时按未开放处理。刷新状态不会创建密钥 |
| 开关 | `POST /api/v1/launcher/image` | 只接受 JSON `{"enabled":true}` 或 `{"enabled":false}`。首次开启才分配，关闭再开沿用原密钥、用量和限额 |
| 续期 | `POST /api/v1/launcher/image-token` | 返回 `data.token`。最长 5 分钟，受设备到期时间约束。只在内存中使用 |

`available` 表示分组、模型和服务组件满足开通条件。`enabled` 表示本机已选择开启。提交前检查 `can_submit`，取回已提交结果时单独检查 `can_poll`。余额或图片额度用尽后仍允许查原任务。最终资格由每次请求的鉴权、限额和结算逻辑决定。图片能力异常时保留对话会话。

可用时还会返回 `group_id`、`group_name`、`models`、`operations`、`billing` 和 `mode`。操作名为 `generate_image`、`edit_image`、`get_image_task`。计费方式为 `balance`，提交方式为 `async`。对话与生图共用账户余额，使用独立密钥计量。启用时会禁用该设备的对话生图桥接。

## 任务接口

以下接口改用短期图片 Bearer 凭证。提交前在本机保存请求号和当前设备身份。每次新操作使用一个非全零、小写标准 UUID，作为唯一的 `Idempotency-Key` 请求头。不要在 URL 中携带凭证。

| 请求 | 约束 |
| --- | --- |
| `POST /v1/images/generations/async` | JSON，最大 64 KiB |
| `POST /v1/images/edits/async` | multipart/form-data，额外提供一个名为 `image` 的图片文件。PNG、JPEG、WebP，最多 12 MiB，单边不超过 8192 像素，总像素不超过 16,777,216。请求体上限为 12 MiB 加 64 KiB |
| `GET /v1/images/tasks/{task_id}` | 读取已知任务。任务号为 `imgtask_` 加 32 位小写十六进制字符 |
| `GET /v1/images/tasks/req_{uuid}` | 提交回执丢失时按原请求号找回，使用原设备的图片身份 |

两类提交均要求清单中的 `model` 以及 1 至 4000 个字符的非空白 `prompt`。选填 `size` 支持 `auto`、`1024x1024`、`1536x1024`、`1024x1536`。选填 `n` 只能为 1。拒绝多图、远程引用、额外字段、重复字段、流式及查询参数。

1. HTTP 202 后保存 `task_id`，遵循 `Retry-After` 查询。查询成功还需读取 `status`。完成时使用 `result.data[].url`，下载时单独核对 HTTPS 和受信任来源，禁止转发 Bearer 凭证。
2. 同一用户和图片密钥下，相同请求号和参数只启动一次处理。不同操作、提示词、模型、尺寸或参考图内容复用同一个请求号会得到 409。余额不足或额度用尽时直接 GET，避免再次提交。
3. 查不到本人请求时返回 404。已登记但缓存丢失或过期，按请求号找回时返回 410。HTTP 超时、404 和 410 均不能据此推断未扣费。不要换请求号自动重投。
4. 请求登记独立于结果缓存。登记提交后、异步处理开始前如果进程崩溃，任务可能一直处于处理中，直至缓存过期。网关不会自动重新执行。由用户核对用量后决定是否发起新的操作。

## 本地验证

在 `backend/` 运行 `go test -tags unit -count=1 -run '^TestLauncher' ./internal/config ./internal/service ./internal/handler ./internal/repository`。数据库测试默认跳过。启用时使用全新、仅监听回环地址的临时 PostgreSQL，端口 57483、测试角色 `whale_test`，并设置 `WHALE_TEST_LOOPBACK=1`。各用例在临时实例内创建独立测试数据库。不要指向现有业务数据库。
