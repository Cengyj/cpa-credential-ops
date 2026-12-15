# 后台任务统一查询

0.33.0 于 2026-11-28 引入统一任务查询。本文记录源码与合成数据验证，不代表 CPA 8318 真实模型、容器重启或上线验收结果。

## 职责与数据来源

```text
浏览器 GET /tasks、/tasks/detail
  → application（合并账号与质量查询）
  → taskquery（筛选、稳定游标、有限页合并、故障分区）
  → quality / login 的只读投影
  → 各自 bbolt 读事务

领域命令 → 原有受理收据、权限复核、worker、领域事务
                              └→ 同事务更新只读任务摘要
```

| 内容 | 权威记录 | 任务摘要的边界 |
| --- | --- | --- |
| 手动和规则检测 | `quality.db/runs` | 执行数量、质量判定、处置状态分别表达；不携带题面、回答或模型日志 |
| 手动规则派发 | `rule_commands_v1` | completed 仅表示派发结束，关联模型运行仍独立执行 |
| 当前凭证处置 | `meta` 中已有处置记录 | 保留未知、attention 和前置条件失败；当前记录被替换后，完整历史仍由原审计入口提供 |
| 登录和安全操作 | `credential-login.db/jobs` | 不读取 SDK 来补邮箱，不暴露 OAuth URL、账号密码、2FA 或日志正文；安全动作已完成部分与未知结果并存 |
| 巡检和转换上传批次 | `account-batches-v1` 与原幂等收据 | 使用持久 HMAC 标识作为只读引用；它不是原命令键，不可拿来取消或重提命令 |

`task_projection_v1` 是两个数据库各自的可重建摘要桶，索引版本体现在桶名。它不拥有任务、许可、调度或命令幂等。域内原记录与摘要共用一个事务，失败同时回滚。打开库时先验证原有权威结构，再在单个事务中重建摘要；旧二进制可能修改过的记录也会重新投影。重建不改原记录字节，不派发任何业务操作。已删除或清理的原记录不会继续出现在列表，原幂等消费保护保持不变。

原质量运行与账号会话仍沿用既有内存模型。本次没有把完整任务复制为第二套可写数据库，也没有加入队列、守护 goroutine 或新端口。

## 当前有序索引和旧读路径

0.35.4 本地源码保留原摘要桶 `task_projection_v1`，并在各领域库中维护可重建的 `task_projection_order_v1`。`taskquery/rebuild.go` 在领域完成权威记录、命令和关联校验后，按当前源行在同一启动事务中建立两棵树。按键排序后批量填充，初次建树填充率为 0.75。正常写入仍采用 bbolt 默认值和原有同步策略。

- 复合键使用对象标识的字节长度和内容、逆序 UTC 秒与纳秒、正序引用。同时间记录保留原先的引用平局顺序。每个对象前缀有计数，桶序号为行数加一。零表示有序树不可用。
- 记录只保存指向原投影的键、活动与待处理标记、CRC32C 一致性校验值。校验值只检测意外不一致，不能用来鉴权。写入、更新、清理与原摘要同事务。无法无损索引时停用派生快路径，实际存储写入错误仍中止原事务。
- `taskquery/ordered.go` 对精确 `object` 用 Seek 定位前缀。匹配计数必须覆盖游标之前的行，且源记录必须仍存在。仅按对象及活动状态查询时，每域只解码最终候选的 `limit+1` 行。带精确对象的 `q`、`kind`、`source` 组合查询核对并解码该对象前缀下全部仍有源行的摘要，按原过滤条件精确计数，再按原比较器合并并发出游标。无对象筛选时仍访问全量排序元数据，无对象的文本、类型和来源过滤继续完整扫描。只读事务内对同一个源桶复用游标并核对 Seek 命中的完整键，写事务不会复用这个游标。未命中对象、缺桶、计数异常、校验不合或无法信任索引时也回到原查询。
- `quality/task_projection.go` 和 `login/task_projection.go` 继续拥有原详情、父子关联、关闭状态与故障检查。故障域不返回半页数据，部分失败不发游标。服务回退到旧实现后，旧版仍可写自己的权威行与原摘要。再次升级时以当时的权威行重建，不从旧库覆盖新写入。

对照测试见 [ordered_test.go](../plugin/taskquery/ordered_test.go) 和 [compound_test.go](../plugin/taskquery/compound_test.go)。本轮没有增加桶、字段、重建或落盘步骤。索引不改变模型调用、停用、删除或恢复权限，也不划分新事务边界。

## 查询契约

官方鉴权路径下新增：

- `GET /v0/management/plugins/credential-ops/tasks`
- `GET /v0/management/plugins/credential-ops/tasks/detail?ref=…`

列表参数：`limit`（默认 30，上限 100）、`cursor`、`domain=quality|accounts`、`kind`、`source=manual|scheduled`、`state=active|attention|finished`、`object`、`q`。多值参数、未知参数及过长值返回 400。`kind` 使用明确字符串，例如 `manual_test`、`scheduled_probe`、`rule_dispatch`、`credential_action`、`login`、`security`、`inspection`、`conversion`。

响应包含 `items`、`next_cursor`、`has_more`、`limit`、`counts`、`partial`。摘要包含稳定 `ref`、领域/类型、对象、来源、原始状态与阶段、可证明的时间、执行进度、独立质量计数、处置状态、说明、是否需处理、结果未知标识、详情路径和可用动作。没有可靠时间的旧规则命令不补造创建/开始时间；新命令及新的批次进度提交记录实际时间。已知来源以外的旧处置不推断为定时或手动触发。

`allowed_actions` 当前为 `view`。取消、确认和账号安全动作继续由原详情页面与领域接口核对权限，任务查询接口没有写操作。引用前缀为 `quality_run:`、`rule_command:`、`quality_action:`、`account_job:`、`account_batch:`。规则定义没有冒充父任务；能证明关联的运行可通过原运行引用打开。

发现转换批次后，通过 `/tasks/detail?ref=account_batch:…&result_offset=0&result_limit=50` 可读取逐项结果。`result_page` 返回 `items`、`offset`、`limit`、`total`、`has_more` 和可选 `next_offset`；默认 50 条、上限 100。每项仅有原输入序号、状态、经过白名单处理的代码和已确认的启用结果，不包含文件名、邮箱、原始命令键、提交引用或凭证内容。结果顺序沿用原收据的追加次序；核对可改变原项的状态，不改变其顺序。批量巡检原收据只有聚合进度，不补造逐账号明细。普通 `/tasks` 列表不下载逐项结果。

游标按不可变的创建时间降序、引用升序排列，并绑定筛选条件。新任务插入及已有任务进度变化不造成翻页位移或重复。它是实时键集分页，不是跨两个数据库冻结的业务快照；筛选字段在翻页期间变化，可能使记录进入或离开结果。需要最新全貌时返回首页刷新。历史时间未知的记录排在已知时间之后。

`counts` 是当前筛选的数量，active 与 attention 可重叠。单一数据域不可读时，其他域仍返回可读结果，`partial=true` 并列出稳定错误来源；失败域的半截结果不会泄漏。部分结果不发出续页游标，避免把不完整集合误当全量历史。完整错误详情和敏感内部错误字符串不进入投影。

## 行为与安全回归

开工基线：`go test ./quality ./login` 分别通过（101.2 秒 / 57.6 秒，包含当前工作树此前已有修改）。新增测试覆盖：

- 517 个跨域任务以 37 条分页访问；首屏之后插入新任务、更新原任务状态，无重复或静默 200 条上限。
- 游标改筛选拒绝；一个域读到一半失败时，仅另一个完整域可见。
- 容器 completed、样本 failed / error / refusal、人工未评审分别表达，不把结束或未判定写成质量通过。
- 原事务回滚时摘要不发布；摘要损坏后重开可恢复，原记录字节不变；原记录删除后详情不可见。
- 质量全局锁、账号全局锁被占用时，新的摘要查询无需等待 SDK 或领域锁；账号库中 257 条历史即使不存在活动会话也可发现。
- 账号投影排除原始邮箱补全、OAuth URL、日志内容；2FA 已保存且后续结果未知时仍显示已完成部分。
- 手动 OAuth 的实际 `awaiting_commit` 状态显示为等待人工确认，进入待处理筛选，不伪装为自动执行或已保存。
- 205 项转换结果可按 100 条取中间页及末页；超过 100 条请求拒绝，明细输出不泄漏原始键、凭证定位或提交引用。
- `existing` 转换结果保留“已存在 / 之前已上传”语义，不误记为未知写入；停用、删除、恢复的 pending 处置列为活动任务，重启后需要核对的 attention 列为待处理。

可复现命令（工作目录 `plugin/`）：

```sh
go test ./taskquery ./quality ./login -run 'TestTask|TestCursor|TestActiveAttention|TestAccountTask|TestDiscoveredBatch'
go test -race ./taskquery ./quality ./login -run 'TestTask|TestCursor|TestActiveAttention|TestAccountTask|TestDiscoveredBatch'
go test ./taskquery ./quality -run '^$' -bench 'Benchmark(BoundedTaskMerge10000|TaskProjectionPage500)' -benchtime=1s -benchmem
TASK_QUERY_MEASURE=1 go test ./quality -run '^TestTaskHistoryMeasurement$' -v
```

## 0.33.0 历史测量与保留的容量问题

环境为 macOS / darwin arm64 / Apple M6，Go 模块要求的工具链。所有账号、运行、回答均为合成数据，不调用模型。以下为单次测量，非容器端到端性能承诺。

| 固定样本 | 结果 |
| --- | --- |
| 10,000 条已生成摘要，合并为 30 条 | 2.70 ms/op；51,975 B/op；22 allocs/op |
| 500 条 × 106,496 字节回答，旧 `/runs?view=summary` 30 条 | 358 µs/op；515,063 B/op；643 allocs/op |
| 同规模，统一任务摘要 30 条 | 762 µs/op；421,891 B/op；5,036 allocs/op |
| 500 条 × 122,880 字节回答，既有历史全量解码 | 约 61.6 MB 留存堆增量；9.995 ms 解码时间 |
| 同规模，30 条完整运行响应 / 任务摘要响应 | 3,715,875 / 17,699 字节 |
| 同规模，100 次旧 summary 读取 p50 / p95 | 302 / 507 µs |
| 同规模，100 次任务索引读取 p50 / p95 | 674 / 1,214 µs |

新查询显著缩小列表传输，避免读取大回答和占用领域全局锁；在 500 条规模下，解码 bbolt 摘要比已有内存 summary 查询消耗更多 CPU，不能宣称查询速度提升。过滤和计数仍扫描摘要，合并保留内存限制为 O(页大小)，并未实现所有筛选条件的次级索引。容器 RSS、生命周期启动时间和原生任务吞吐由集成验收另行记录。

全量历史正文仍驻内存，是明确保留的后续容量问题。不能直接清空 `Engine.runs` 内的 `Sample.Output`：当前人工评审、保留窗口、历史清理和其他状态事务都会重写整个 Run，这会在下一次写入时擦掉持久化答案。安全的下一步需要将正文权威与活动/终态元数据分开，并审计每个写入路径的读取与保留语义，再验证迁移、回滚和崩溃窗口。当前索引不改变这项约束，也没有把原内存占用的下降写成成果。
