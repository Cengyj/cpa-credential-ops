# 官方 CPA 插件管理接口

插件接口使用已鉴权前缀 `/v0/management/plugins/credential-ops`。下文以 `/v8/management/` 开头的路径是 CPA 自身的完整管理路径。

## 按样本读取原始响应

自 0.35.8 起，`GET /runs/detail?id=<运行ID>` 中的 `samples[]` 和 `controls[]` 可以包含 `response_capture`。`output` 仍为提取出的答复，空字符串也可能对应一段已读取的原始响应。旧记录和未发起模型请求的样本可以没有该字段。列表、普通详情、审计和常规导出不附带独立保存的原文。

仅在需要时，以同一运行的 `id` 和对应的 `response_capture.id` 请求 `GET /runs/response?id=<运行ID>&ref=<32位小写十六进制引用>`。每次请求均须通过 CPA 管理鉴权。成功时返回 `{"run_id":"…","capture":{…},"body":"…"}`，设置 `Cache-Control: no-store`。解开外层 JSON 后，`body` 是可直接保存的 UTF-8 文本，可能包含换行、残缺 JSON 或非成功 HTTP 的错误信息，客户端应按纯文本展示。

|字段|含义|
|---|---|
|`source`|`provider` 为直连上游的 HTTP 正文，`management` 为 CPA API-call 回执内层的 `body`，`host` 为官方 SDK 交给插件的内容，可能已由 CPA 转换协议。|
|`format`、`http_status`|`sse`、`json`、`chunks` 或 `text`。无分隔符的回调片段按接收顺序拼接。未取得 HTTP 状态时省略状态码。|
|`received_bytes`、`stored_bytes`|插件实际读取与保存的正文字节数，按 UTF-8 计。读取中断时无法推断上游原本会发送多少字节。|
|`read_incomplete`、`truncated`、`redacted`|分别表示未读完、仅保存部分内容、已遮盖字段。省略等同于 `false`。脱敏标记可能长于原值。|
|`diagnostic`|可选的固定诊断说明，不含任意上游错误字符串。判题仍使用原有执行状态和质量判定。|
|`unavailable`|没有正文引用时可为 `empty`、`sensitive`、`binary`、`unverified`、`capacity`，依次表示未取得正文、敏感内容无法安全分离、非文本、来源未核实或空间不足。|

只接受各一次 `id` 与 `ref`。参数无效返回 400，跨任务、引用失效、历史清理或正文因限额被回收时返回 404。正文先于测试结果过期时，样本仍保留最初的留存摘要。重读只查本地库，不重放模型请求。参见[留存范围与清理](PERSISTENCE_CN.md#模型响应正文)。

## 0.35.6 的思考强度目录

智商测试可用当前浏览器的管理权限读取同源 `GET /v8/management/routing/model-definitions/codex`。请求不带查询参数或正文，不跟随重定向。仅当 `/targets` 中可用的 Codex OAuth 账户缺少注册模型对应的 `reasoning` 键时查询。响应须有 `channel: "codex"` 和 `models` 数组。页面仅按唯一且精确匹配的 `id` 使用 `thinking.levels`、`max`、`zero_allowed` 与 `dynamic_allowed`。已有的显式空值和限制始终保留。

此读取无需后台管理授权，不改变 `/targets` 的内容或 `POST /runs` 的格式。选择普通档位仍提交 `parameters.reasoning_effort`，选择默认时省略该字段。浏览器不从目录授予 `persistent`，该模式仍需插件在受理和执行时独立核实。

## 0.35.5 的展示目录与手动受理

`GET /targets?limit=100&offset=0&view=catalog-v1` 可选。范围和普通目录一致，按公开 `auth_id` 升序返回当前可见投影。普通分页的 `limit` 上限仍为 100。该查询只用于读取，不能建立后台授权。每次还提供 `snapshot`、`provider_directory_verified`、`capabilities` 和可选的供应商诊断。新服务提供 `manual_binding_version=1`，表示手动请求可携带身份版本。

|响应|消费约束|
|---|---|
|普通 `items`|旧服务、小目录或超过字典限制的目录使用原分页。按当前已接收数量推进 `offset`，续页沿用首次 `snapshot`。总数、快照、绑定协议与能力上下文必须一致。空页、偏移异常、空标识、重复标识和超出总数均报错。目录快照过期只从零重开一次。旧端无错误码的目录 409 沿用该规则，其他明确冲突不重开。|
|`view=catalog-v1` 且含 `catalog`|仅支持 101 至 8192 项、最多 512 个唯一配置且字典编码不超过 768 KiB。超过保守预算也可提前返回普通分页。`catalog.entries` 必须等长于 `total`。每项的 `id/i/v/e` 分别恢复 `auth_id/auth_index/identity_version/email`，`p` 为 `catalog.profiles` 的零基下标。配置保留该行其余全部公开字段。不同能力、处置和暂停证据不能合并。|
|`view=catalog-v1` 且含 `same_as`|预检使用同样的第一页参数并附 `fresh=1&basis=<旧快照>&ordinal=<选中行零基序号>`。服务重新扫描，要求连接修订、状态、目录策略代次、数据修订和供应商核实结果一致，新旧完整字典编码逐字节相等才返回 `same_as`、`ordinal`、完整的当次 `target` 及新快照。浏览器还核对旧快照、行数、序号、完整性及身份。旧依据不在窗口内、字典变化或无法复用时返回新字典或普通分页。|

浏览器只发布校验完整的结果。未读完的列表不能判定对象缺失，未核实的供应商目录不能授予执行资格。新规则视图和兼容分页均只发布完整列表。客户端换页或切换身份后丢弃旧读序列。前端索引、浏览器缓存和快照标识仅用于显示及减少传输。后端受理和每份执行前独立取证。详见[页面与查询数据流](READ_PATHS_CN.md)。

`POST /runs` 除了原有的 `expected_object_type` 与 `expected_auth_index`，还可提交 `expected_identity_version`，与当前对象逐字匹配，最长 512 字节。不把该字段写入规则配置。旧客户端仍可按原协议提交。新页面对未声明支持的服务省略该字段，并区分两种请求形态的操作摘要，避免同键变更参数。

查询 `GET /runs/detail?idempotency_key=…` 时只接受匹配原键且来源为 `manual_test` 的有效任务。收到 ID 后还须匹配该 ID。普通 404、冲突、网络中断、超时、无效响应以及 5xx 继续只读核对。业务 `410 gone` 表示原记录已清理，禁止重放。`400 invalid_request` 等确定未受理的业务拒绝与已受理后执行失败分别处理。

自 0.35.7 起，原请求从未确认过任务 ID，且查询返回业务 `404 command_not_accepted` 或带有精确消息 `not_found: submission receipt` 的业务 `404 not_found` 时，用户可以直接点击「开始测试」。页面先复查原键。仍未查到时，同配置重试沿用原键，修改后的配置使用自己的操作键。旧键保留供后续核对，不与其他参数混用。每次提交都要重新核实目标和能力，恢复页面和轮询不会提交测试。

## 规则的一致性读取

公共路由和普通分页的最大页长 100 均保持原状。仅管理 GET 可协商 `rules-v1`。每次请求，包括续段和带依据的重读，均需独立通过宿主鉴权。管理响应不可经公共资源地址读取。

|步骤|请求与结果|
|---|---|
|首次读取|`GET /rules?limit=100&offset=0&view=rules-v1`。服务从一次加锁的引擎状态捕获完整成员与处置关系。正文是按公开规则 ID 升序排列的 `items` 和 `orphaned_handling`。规则内的 `handling` 和孤立处置分别按 `auth_id` 升序排列。每条有归属的处置携带 `owner_rule_id`。孤立项允许保留已不存在的归属。|
|响应封装|外层 `view`、`snapshot`、`digest`、`total`、`orphaned_count`、`size`、`offset` 标识协议、捕获、内容、两类数量、完整文档字节数和起始位置。`part` 是内层 JSON 的一段字符串。只对解开外层字符串后、尚未解析或重排字段的完整 UTF-8 正文做 SHA-256 校验。普通分页的 offset 按行，此处按内层字节。|
|续段|当已收字节数小于 `size`，以 `GET /rules?limit=100&offset=<已收字节>&view=rules-v1&snapshot=<首次标识>` 继续。每段最多 768 KiB，在完整字符边界截断。外层 JSON 转义、宿主封装、HTTP 头和压缩流长度另计。总数、摘要与快照必须一致，且只能从既定边界续读。|
|同内容重读|首页可加 `basis=<上次完整快照>`。服务重新捕获公开内容并计算摘要，同时比较权限、连接、调度开关及相关代次。仍相同才以 `same_as` 替换 `part`，另发新的 `snapshot`。不命中或进程重启均返回完整新投影。禁止把校验命中当作写入许可。|
|上限与失效|每个引擎最多同时 2 次捕获、6 个视图读取。当前缓存最多 8 个快照、64 MiB 内层字节，单段仅留元数据，续段窗口 2 分钟。单份正文上限 64 MiB，规则和处置各限 65,536 条。超限、引擎故障或繁忙均明确失败。连接状态、授权或对象目录策略变化使原续段失效。遇 `409 snapshot_expired` 丢弃全部暂存段，仅从零重开一次。|
|向后兼容|旧请求仍使用 `GET /rules?limit=100&offset=<行号>`。旧服务按原契约返回普通页时顺序串读。仅在首次协商明确返回 `422 unsupported_view` 或 `422 unsupported` 时改用旧首页。新协议损坏、无法核对或再次过期时，保留上次完整展示并限制操作。无快照时，即使总数、顺序、唯一性及孤立处置校验均通过，也无法察觉所有同 ID 内容变化。|

视图反映一次引擎捕获时刻。设置、实时统计、活动记录、登录和目标目录有各自的读取时点，不能据此推断跨接口事务一致。新动作仍向原领域提交，处置确认前独立读取完整新投影，并由后端复查。

## 账号列表的条件响应

`GET /login/accounts` 的查询参数规则不变。只有完整构建提供账号管理。客户端首次在该路径上发送 `X-Credential-Ops-Accounts: accounts-v1`。服务返回原 `items` 并在同名响应头附 `accounts-v1=<64 位小写十六进制校验值>`。下次可原样带回该头。旧浏览器、省略该头或不识别协议的旧服务仍走全量。重复头或格式错误的已知版本校验值会被拒绝。

服务端每次仍读取本地账号和原有宿主证据。完整、有序的公开响应经 SHA-256 后由领域日志的独立用途 HMAC 核实。完全匹配才返回 HTTP 200 和 `{"same_as":"<校验值>","total":<行数>}`。返回的校验头、既有依据、行数和当前会话均须匹配。短响应缺头、矛盾或损坏会使展示失效，下一次读取要求全量。该值不进 URL、不持久化到浏览器、不读写任务。账号详情、登录目标和其他路由不接受它来代替读取。

## 0.34.1 规则删除与命令恢复

`DELETE /rules` 携带 `id`、`revision`、`idempotency_key`，持久受理后返回 202 和 `kind=delete` 的命令回执。先撤销规则运行资格，再由后台取消并等待实际操作收尾，最后清理规则所属历史、普通处置、关联边及查询索引。删除不修改 CPA 中的凭证和供应商状态。

使用 `GET /rules/commands?idempotency_key=原命令键` 查询进度。`deletion.stage` 为 `revoked`、`draining`、`cleaning` 或 `completed`；等待期间的 `waiting_reason` 区分扫描、任务和真实外部写入。多个窗口以不同命令键删除同一版本时，每个受理键均持久关联同一删除流程；响应丢失或重启后，仍按各自原键查询，不产生第二次删除任务。旧版本回执中返回原受理键的恢复兼容路径保留。

只有实际清理结束才返回 `completed`。此时删除凭据不再携带规则映射；原创建和运行命令变为无业务载荷的 `consumed`，不能重放创建规则或派发模型调用。命令完整性异常时拒绝恢复受理，不能用 404 代替已丢失的收据。[持久化校验边界](PERSISTENCE_CN.md)

## 0.33.0 统一后台任务查询

`GET /tasks` 按 `domain`、`kind`、`source`、`state`、`object`、`q` 筛选；`limit` 默认 30、上限 100，使用与筛选绑定的 `cursor` 续页。摘要分别返回执行进度、质量结论、处置状态、待处理原因和可用详情动作。`GET /tasks/detail?ref=…` 定位原持久记录；转换批次另支持 `result_offset` / `result_limit` 读取有界逐项结果。引用不是原命令密钥，不可用于重提或取消。

两接口只读，业务仍由原领域事务拥有。部分源失败返回明确的 `partial` 和错误来源，不把不完整列表伪装为全量；未知外部结果不产生自动重试授权。详见[字段、游标与迁移契约](TASK_QUERY_IMPLEMENTATION_CN.md)。

规则的 `max_results` 单独控制每个对象的历史窗口，默认 100，显式接受 1 至 200。单轮计划可大于窗口。终态与处置保存后裁剪主测样本，`pruned_samples` 为已裁剪条数，`pruned_sample_slots` 提供可核实的原模型与序号。人工复核继续提交原始记录序号。后台保护在途和未决证据。[规则保留与兼容用例](../plugin/quality/result_limit_test.go)

普通及 `view=summary` 的 `GET /metrics` 使用相同的保留样本计算通过率和覆盖率。覆盖率分母按冻结计划扣除已知、且没有保留重复记录的被裁剪位置。旧历史只有裁剪条数时，`unlocated_pruned_samples` 说明有多少位置无法确定，此时覆盖率为下限。`planned` 与 `unlocated_pruned_samples` 通常返回 JSON 整数，累计超过 9007199254740991 时返回精确十进制字符串。`coverage` 为数值，没有计划位置时为 `null`。[统计实现](../plugin/quality/metrics.go) · [大计划和旧数据回归](../plugin/quality/metrics_test.go)

`GET /login/logs?id=任务ID` 可带 `cursor` 和 `limit`（1 至 200）。服务从同一条持久化记录核对任务 ID、删除标记和日志。返回的事件序号大于游标。整段保留窗口的范围由 `first_id`、`last_id`、`retained_count`、`truncated` 描述，本页由 `has_more`、`next_cursor` 描述。早期日志可省略 `event` 和部分字段，原记录的级别和 `legacy` 标志照常返回。[日志实现](../plugin/login/logs.go) · [分页兼容测试](../plugin/login/logs_test.go)

任务历史已删除或任务不存在时返回 `404 not_found`。记录内 ID 错配、序号损坏、未知日志格式或诊断字段含未识别文本时，返回 HTTP 503，顶层字段为 `code=storage_unavailable`、`source=plugin`、`outcome_unknown=false`。坏行保持原样，相邻健康任务可以独立查询。同步失败时可重读同一任务，无需提交新的登录命令。[日志完整性与旧版回归](../plugin/login/logs_integrity_test.go)

任务摘要独立于事件日志。正式详情、包含该任务的历史页和原键回执在摘要诊断字段损坏时返回 `503 storage_unavailable`，修复存储前保留原命令。干净的事件仍可按任务 ID 读取。账号列表会对关联的异常任务提示存储故障，保留该账号其他资料。页面只能取得旧摘要时，导出用 `read_incomplete=true` 标注；重新取得当前摘要及对应修订的事件后可以恢复完整状态。[摘要投影规则](../plugin/login/job_diagnostics.go) · [查询与回执回归](../plugin/login/job_projection_integrity_test.go)

规则创建与立即执行通过 `GET /rules/commands?idempotency_key=原命令键` 查询收据，手动测试通过 `GET /runs/detail?idempotency_key=原命令键` 查询。已注册的插件返回结构化 `404 command_not_accepted` 才表示本次查询未找到收据。若收到普通路由 404，先从 `GET /v8/management/plugins` 核实插件已注册。质量库启动检查失败时，宿主仍可正常鉴权并返回插件登记信息，插件路由暂不可用。保留原命令键，恢复完整数据后再查。[官方宿主验收](../artifacts/verification-commercial-rounds/final/qa-quality-store-new.json) · [持久化与恢复](PERSISTENCE_CN.md)

> 0.32.1 源码增加鉴权只读接口 `GET /v0/management/plugins/credential-ops/login/commands?id=原请求键`。返回 `accepted` 和确切任务 ID 时，从 `job.status` 读取执行进度；`failed`、`expired` 与 `reconciliation_required` 保留各自含义。专用 `404 command_not_accepted` 表示查询时没有该命令。关联缺失时不得使用账号最近任务代替。该查询不创建新任务。[账号命令实现](../plugin/login/job_commands.go)
>
> 规则创建、异步派发、账号批次、稳定分页及后台连接状态见[服务和命令契约](SERVICE_LIFECYCLE_0_32_CN.md)。

> 官方插件新增 `GET /connection`、`PUT /connection` 和 `DELETE /connection`，前缀均为 `/v0/management/plugins/credential-ops`。请求字段、配置修订、回执及错误码见[后台连接和恢复](BACKGROUND_CONNECTION_CN.md)。
>
> 当前官方 CPA：`GET /v0/management/plugins/credential-ops/rules/question-preview?id=logic-candy` 在管理鉴权后只读返回固定题的 ID、版本、题面和参考答案；未知、随机、自定义或视觉题返回 404。一般 `/questions` 列表仍不含参考答案。规则范围、Cron、保留条数及官方能力限制以[质量观察说明](QUALITY_SCOPE_CN.md)为准；下文 v8 业务路由表是早期补丁宿主的历史记录。
>
> 官方接口 `GET /v0/management/plugins/credential-ops/runs?view=summary` 按运行 ID 返回摘要。同一对象的不同轮次各占一条。`config.subject_auth_index` 和 `config.provider_name` 分别按当轮保存的值返回。准入跳过的原因在 `skip_detail` 中，目录预检见 `preflight_detail`，已申请取消的轮次返回 `cancel_requested: true`。
>
> 手动提交 `POST /v0/management/plugins/credential-ops/runs` 可附 `expected_object_type`（`oauth` 或 `provider`）及 `expected_auth_index`。插件用服务端读到的 CPA 对象核对这些前置条件，类型或索引变化返回 409。旧客户端可省略这两个字段。同一幂等键和相同请求可再次取得原运行回执。规则用自己的固定对象绑定。
>
> `GET /targets` 的 `manual_disabled` 表示 CPA 业务停用。对停用对象，`manual_probe_available` 表示目录支持发起手动定向测试，`manual_probe_reason` 给出已知阻断原因，`manual_probe_models` 是该对象可核实的模型清单。手动测试仍通过原有 `POST /runs` 提交。插件在受理时及执行每个样本前重新核实绑定和配置。结果只进入手动测试记录。
>
> 新建或明确改选固定规则时，可在规则保存或范围预览请求提供 `expected_target_object_type`，并提供 `auth_id`、`provider` 和 `target_auth_index`。来源或定位发生变化返回 409。服务器在读取当前目录后记录已核实的 `target_object_type`。老客户端省略预期来源时，以服务端受理时的目录为准。
>
> 摘要仅投影已记录的三种 `samples[].evidence.path` 值，即 `provider_config_probe`、`provider_native_probe` 和 `cpa_management_probe`。未保存或未识别的路径省略。样本执行状态、错误与答案判定分别保留。完整冻结配置和已处理样本见鉴权接口 `GET /v0/management/plugins/credential-ops/runs/detail?id=运行ID`。
>
> 0.15.0 新增鉴权账号安全操作和本地完成接口，见 [重置 2FA 与退出设备](OPENAI_ACCOUNT_SECURITY_CN.md)。

> 2026-11-17：官方兼容版已改为独立插件，详见 [官方单插件方案](OFFICIAL_PLUGIN_CN.md)。本文保留补丁宿主的历史实现/部署记录；本机 8317 已按用户确认更新为官方 CPA + 插件 0.14.0，详见 [本机升级记录](LOCAL_OFFICIAL_UPGRADE_CN.md)。

# 0.3.0 鉴权 API 与存储

业务前缀为 `/v8/management/plugins/credential-ops`。公共 `/v0/resource/plugins/credential-ops/{index.html,app.js,client.js,view.js,style.css}` 只返回静态 GET，无模型调用和状态变更。业务路由精确匹配，管理鉴权与 remote-access 策略由宿主执行；管理密钥仅存在页面内存，不保存到插件或回环请求。

## 当前规则

质量暂停后，主体、control、judge 三种角色都不能执行模型请求；自动或手动复测均不支持。旧复测/自动恢复配置不再生效。人工释放完成后，相关规则保持停止：没有剩余质量限制时为 paused，否则继续 awaiting_release。必须显式恢复规则才能产生新的检测。

## 路由

| 方法 | 路径 | 内容 |
|---|---|---|
| GET | /targets | 脱敏目标、身份、模型/reasoning、人工禁用/质量暂停/有效状态 |
| GET | /questions | 题目列表，不含参考答案 |
| GET / POST / DELETE | /presets | 保存/加载/删除配置，不执行 |
| GET / POST | /runs | 历史 / 异步提交；暂停依赖在入队前拒绝 |
| GET | /runs/detail?id= | 冻结配置、样本、control 样本和独立状态 |
| POST | /runs/cancel | `{id}`，幂等取消 |
| POST | /runs/review | `{id,sample_index,verdict,note}`，人工评审 |
| GET / POST / PUT / DELETE | /rules | 规则 CRUD；修改/删除检查 revision |
| POST | /rules/run | `{id}`，仅未暂停且版本有效的规则可运行 |
| POST | /rules/pause | `{id,revision,paused}`，停止/显式恢复检测规则 |
| GET | /actions | 宿主权威暂停动作 |
| POST | /actions/preview | `{rule_id,action_id,action_revision}`，人工释放预览 |
| POST | /actions/release | 相同动作绑定，人工 CAS 释放；始终停住相关规则 |
| GET | /history | 运维审计 |
| GET | /metrics | 质量率、覆盖率、来源尝试、用量、延迟与 UTC 日用量记录 |
| GET / PUT | /settings | 当前配置与更新 |

分页为 offset（默认0）、limit（默认50，最大100），返回 `{items,total,offset,limit}`。GET /runs 支持 source=manual_test或scheduled_probe，其他值返回400；相同时间以ID稳定排序，先分页后复制输出。创建运行返回202与 `{run_id}`，再鉴权轮询；不是 SSE。JSON body 最大128KiB，拒绝重复字段和未知字段。

`GET /targets` 的首页另返回 `snapshot`。续页携带原值可读取当时的有序目录，原快照过期或被淘汰后返回 `409 snapshot_expired`。多个首页读取共享一次扫描。若扫描期间插件确认了凭证重新授权或处置归属变化，服务会让这些读取共享一次新扫描。两次扫描都遇到变化时，首页返回 `503 unavailable`、`source=plugin`、`retryable=true`。在同一后台管理连接状态和修订号内，此前签发的续页仍按原有效期读取。后台管理授权建立、替换、清除或状态切换后，过往的续页返回 `409 snapshot_expired`，过往的 `basis` 不能换取 `same_as`，即使目录内容相同。扫描期间后台连接变化也执行上述一次重读规则。正式准入和外部写入各自读取当前证据。[目录实现](../plugin/quality/directory_pages.go) · [并发分页回归](../plugin/quality/directory_pages_test.go)

`GET /targets` 中，可选的 Codex API Key 路由带有 `object_type: "provider"`、`is_provider: true` 和 `provider_family: "codex"`。文件凭证的对象类型为 `oauth`。手动请求通过 `expected_object_type` 和 `expected_auth_index` 绑定所选来源和索引。规则的 `object_types` 可同时包含 `oauth` 和 `provider`，默认只含 `oauth`。供应商组使用目录中的 `provider_group_id` 填写 `target_group`。配置组只定义检测范围。旧 `authorized_groups` 请求字段会被忽略。Codex 路由按规则中的 `action` 处理答错，可仅检测、暂停或删除触发的路由。

错误结构为 `{error:{code,message}}`。参数错误返回 400，记录缺失返回 404，版本、幂等键或暂停状态冲突返回 409，队列已满返回 `429 queue_full`，存储准入超限返回 507，不可用返回 503，不支持的能力返回 422，幂等结果已过保留期返回 410。暂停凭证在入队前被拒绝。CPA 管理限流和模型上游 429 各有独立来源，只有已确认的上游账户配额耗尽可以匹配相应错误策略。[上游错误处理](QUALITY_UPSTREAM_ERRORS_CN.md)

`pause_rule` 仅作为旧客户端兼容输入；false 不会继续启用检测。当前 UI 不提供“解除后继续自动检测”选项。

若人工释放已在宿主完成、随后剩余限制查询失败，返回503并明确“owned pause released; remaining restrictions await reconciliation”。此时相关规则继续停止，保留待对账标记；刷新动作和目标状态确认结果，不把错误响应解释为宿主必然未释放。

## 运行和规则配置

```json
{
  "auth_id":"offline-a", "provider":"offline", "models":["real-model"],
  "question_id":"logic-boxes", "samples":1,
  "parameters":{"max_tokens":1024,"stream":true},
  "judge":{"mode":"deterministic"}, "idempotency_key":"operator-job-001"
}
```

`POST /runs` 的 Codex 手动测试可用 `parameters.reasoning_effort="persistent"` 请求“持续工作”。仅限单个 `gpt-6.3-astra`、人工评阅且无对照。当前模型或已核实的供应商配置必须在 `thinking.modes` 中声明该模式。提交及每份回答执行前均会核对。测试记录保留 `persistent`，发送给 Codex 的 Responses 正文使用 `reasoning.effort="disabled"`，调用方不能直接提交 `disabled`。旧宿主未声明支持时不会自动降档。规则检测和判题不使用该模式。

`samples` 指每模型的份数，默认 1。手动测试、定时和立即执行的规则均可指定正整数。每个对象计划的份数（模型数 × 每模型份数，带对照时再乘 2）须能在 Go 和 JSON 客户端精确表示。模型数、temperature、reasoning_effort、每次请求的输出 token 上限均由服务端检查。custom 题可提供 prompt、review_standard，二者共同冻结；不得改内建题面后继承原答案。视觉/自定义题默认没有确定性 oracle。

新建质量规则时，每份样本的输出上限默认取当前实例的 `max_output_tokens`（默认 4096，可配置为 16–32768）。已有规则沿用保存的数值，可在规则编辑器的「每份输出上限（token）」中调整。保存后，新启动的轮次使用新额度，已有运行记录保留原额度。

直接提交任务时，若 `parameters.max_tokens` 缺省或为零，人工评阅（`judge.mode=manual` 或不指定）下的内置 `visual-pelican-html` 使用实例上限，`GET /questions` 在这道题上返回 `manual_output_tokens`。其他人工题使用 `min(2048, max_output_tokens)`，直接提交的非人工评阅任务使用 `min(1024, max_output_tokens)`。省略 `temperature` 不等于传入 0。显式 `parameters.max_tokens` 超出实例允许范围时会被拒绝。

原生模型流式回调按解码后的 UTF-8 正文字节执行 `max_response_bytes` 限制。每个响应帧和整条流另设有限的接收额度，覆盖 JSON 包装及 SSE 元数据。回答超限、响应帧超限、累计传输超限均保留此前收到的正文并报告各自原因。上游明确返回 `finish_reason=length` 或 Responses 的 `response.incomplete` 终态确认 `max_output_tokens` 时，样本状态为 `incomplete`。定向 Codex 路由可保留经核实的终态助手正文及用量，单独的增量或推理内容不会计为回答。

可选 control_auth_id/control_provider 与 seed 用于随机题有效对照。judge mode为 deterministic/manual/llm；LLM 需要独立 auth_id/provider/model。任何依赖被质量暂停都会阻止整个运行。答案仅提供给独立 judge，不发送给被测模型。

规则增加 name、action（observe_only或pause_credential）、enabled、scheduling_enabled、automatic_pause、interval_seconds或cron、timezone、fail_threshold、retention_days。默认失败门槛3，范围1..100；间隔60..2678400秒；保留1..365天。规则 status为 detecting/paused/awaiting_release，由服务端状态导出，不能由客户端修改来绕过限制。

官方宿主插件 0.25.0 的观察规则表单使用 `activation`：`keep` 保留既有授权（新建时仅手动），`start` 为本条规则授权定时检测，`stop` 撤销其定时检测。它与规则字段在同一次存储事务中提交，不修改实例级定时许可。响应中的 `timer_active` 表示该规则当前是否获准定时运行，并非是否存在匹配凭证。旧客户端不传 `activation` 时仍沿用旧字段。显式调用原实例级停止接口会一并撤销逐条定时授权。

automatic_recovery、pass_threshold、pass_count、retest_seconds 不再是新 API 的可配置能力。旧数据库/旧宿主 YAML 在迁移时忽略其运行意义；新 JSON 设置不接受这些已移除参数。action_id、归属、身份与计数由服务端维护，编辑仍保留既有动作归属并执行 revision 检查。

全局可配置开关仅 scheduling_enabled与automatic_pause。workers、queue、data_dir 修改需要宿主重配。各资源字段范围以 types.go为准；示例在 artifacts/config。

## 存储与迁移

宿主 auth-dir/quality-state.db保存独立身份、活动暂停和已释放墓碑，插件卸载后继续生效。插件 data_dir/quality.db为schema2的bbolt，保存meta/runs/rules/audit/usage/idempotency/presets。新目录0700、文件0600。

schema1升级保留历史与动作，不删除数据库，不发起复测，不自动释放。旧queued/running标记interrupted。已暂停主体及相关control/judge依赖规则停止；schema2规则不能因旧恢复开关、历史通过结果或到期计时器自动恢复。

跨库使用持久意图与 host action_status 对账。释放墓碑阻止重复请求，人工释放或对账后仍需显式启用规则。UTC 日用量涵盖主体、对照和判题调用。被动生产仅保存脱敏事件，排除原始 Source、凭证和生产全文。

审计或被动指标数据损坏/读取失败时返回503，不再伪装成空历史或零指标。缺失或非法的历史流量来源归入unknown，不能自动归入production。

从 0.34.8 起，插件取消智商测试与质量运维的每日 token 额度。完整 `GET /metrics` 用兼容字段 `budget` 返回 UTC 日用量记录。`day` 标明归属日期，`calls` 计入已登记的调用，`reserved_tokens` 累计各次请求的输出 token 上限，`known_tokens` 累计上报的实际用量，`unknown_usage` 计数缺少用量的调用。手动、立即执行、定时、补检、恢复复检、对照与判题共用这份统计。跨午夜完成的调用计入原准入日，`budget:YYYY-MM-DD` 按保留期清理，在途日期受保护。`GET /metrics?view=summary` 的 `known_tokens` 汇总保留的测试样本及相关判题和对照。设置接口接受旧客户端在 `PUT /settings` 中附带 `daily_tokens`、`daily_calls`、`max_samples`，并忽略这些旧限额。

历史运行保留原失败原因。`token_budget_exhausted` 表示当时的每日额度阻止了对应模型请求，`judge_token_budget_exhausted` 表示独立判题请求未发出。更早的 `budget_exhausted` 与 `judge budget exhausted` 只记录了调用或判题预算不足，无法区分触发的是次数还是 token 限额。升级不会重发这些任务。主动任务缺少 usage 时显示未知，被动 ABI 无法证实的零用量和未标记 `tokens_known` 的旧事件按 `unknown_usage` 统计。


## OpenAI 登录（0.4.0）

新增宿主鉴权前缀 `/v8/management/credential-logins`，不经过插件 Management RPC 传递秘密。接口包含 capabilities、targets、start、jobs、detail、candidate、callback、cancel、discard、commit 和 vault/status、vault/entry。写请求必须包含 Idempotency-Key；完整字段和限制见 [OPENAI_2FA_IMPLEMENTATION_CN.md](OPENAI_2FA_IMPLEMENTATION_CN.md)。公开静态 GET 新增 `login.js`，不承载业务操作。


## OpenAI 账号管理（0.5.0）

新增受保护的 `/v8/management/credential-logins/accounts` 列表及 `/accounts/import`、`/accounts/entry`、`/accounts/start`、`/accounts/inspect`、`/accounts/settings`。账号列表返回完整邮箱和身份字段，受鉴权保护的详情接口提供已保存的明文资料；所有写入使用原有幂等日志，修改和删除采用 revision。完整字段、请求限制、巡检证据和自动重登条件见 [账号管理与巡检](OPENAI_ACCOUNTS_CN.md)。

UI 8.4.0 对应宿主增加登录代理字段：`PUT /accounts/settings` 的 `login_proxy_url` 设置默认代理；`POST /accounts/import` 的 `proxy_url` 应用于本批账号；`PUT /accounts/entry` 的 `proxy_url` 修改账号覆盖；`POST /start` 的 `proxy_url` 仅用于本次临时登录。更新请求省略代理字段保留原配置，传空字符串恢复继承，`direct` 明确直连。账号响应包含 `proxy_url`、`effective_proxy_url` 和 `proxy_source`；最新失败任务以 `last_job_error_code`、`last_job_error_stage`、`last_job_error_reason` 展示，任务本身提供 `error_stage` 和 `error_reason`。诊断值使用有限枚举，不返回网页内容或回调秘密。代理优先级和支持范围见 [登录代理说明](OPENAI_LOGIN_PROXY_CN.md)。


## OpenAI完整账号视图（0.6.0）

新增受管理鉴权的 `GET /v8/management/credential-logins/accounts/detail?id=...`，返回 `{account,credentials:{email,password,totp_secret}}`，用于管理员明确打开账号资料。账号、任务、目标、候选和资料库状态新增完整 `email`；目标与候选提供完整 `account_id/user_id`。旧 masked 字段仅为兼容，新UI不使用。普通列表不携带密码/TOTP，任务报告带完整邮箱和身份信息。身份不能可信还原的历史任务返回空值。详情不缓存，也不落入幂等或普通任务记录。

TOTP 在导入、资料更新及登录请求的共享输入边界验证：支持有效 Base32 或 SHA-1／6 位／30 秒的 `otpauth://totp`，非法格式返回 `invalid_credentials`；错误导入不写入任何账号，错误更新保留旧资料。原始密钥文本和密码空白不因校验改变。执行边界改进见 [toSub2 Go 逻辑对照](TOSUB2_GO_REFERENCE_CN.md)。
