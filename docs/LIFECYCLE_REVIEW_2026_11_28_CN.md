# 2026-11-28 后台生命周期与存储复核

本页记录本次源码检查、隔离 Go 测试和部署工具审查，不代表 8318 已完成重启或真实模型验收。启动基线为 `0b2ffc9` 加工作区原有未提交修改；本轮保留这些修改。CPA 宿主保持只读，业务仍由官方 `/v0/management/plugins/model-quality/` 鉴权，回环调用仍使用 `/v8/management/`。

本页之后完成的 8318 原卷冷备部署、真实重启及最终 UI 14.1.1 页面验收，单独记录于[主交付报告](OPTIMIZATION_2026_11_28_CN.md)。其结果不改变下文源码/夹具证据的适用范围。

## 调用图、职责和数据权威

```mermaid
flowchart LR
  UI[浏览器：身份恢复、命令、查询] --> CPA[CPA 官方管理鉴权]
  CPA --> Runtime[engineRuntime：实例与回调租约]
  Runtime --> App[application]
  App --> Login[账号 Service：任务、批次、安全记录]
  App --> Quality[Quality Engine：规则、运行、证据与归属]
  Quality --> MC[ManagementClient：一个连接池与健康协调器]
  MC --> Loopback[容器回环 CPA v8 管理 API]
  Login --> SDK[CPA 公共 SDK / 内嵌 Go Sobek]
  Quality --> SDK
```

| 责任 | 权威状态 | 关键边界 |
| --- | --- | --- |
| 原生生命周期 | `engineRuntime.current`、回调租约与服务上下文 | 相同配置不重建；替换先停止准入、取消旧上下文、排空回调，再关闭旧库 |
| 后台授权 | 私有 `management/connection.json`，内存只保存当前修订 | 一个实例一个协调器；普通 GET 只读；候选通过回环验证并持久保存后才切换 |
| 账号与命令 | `credential-login.db` 的 accounts/meta/jobs/idempotency | 已受理命令、账号绑定与任务在事务内关联；任务不依赖浏览器生命周期 |
| 凭证写入 | `login-receipts.db/receipts`，账号侧批次和质量侧等待收据 | 可能写出但未确认时保留待核对，读取和重启不重新发出写入 |
| 账号安全 | 私有 security 操作记录、账号资料和任务状态 | 已确认的新种子先保存；未知 reset/logout 不重放 |
| 质量测试与策略 | `quality.db` 的 runs/rules/meta/audit/usage/idempotency | 手动测试无处置授权；历史暂停、普通停用、删除与未知写入继续独立 |
| 新任务展示 | 领域记录生成的派生索引 | 仅用于发现和分页，不替代上述命令或副作用收据 |

后台管理状态、浏览器访问、展示读取与任务状态本来已有独立所有者。本轮保留该结构，没有引入第二套验证器、任务队列或数据库服务。`ManagementResponse` 仍是缓冲响应；刷新继续使用鉴权读取。

## 已有能力、证实缺陷与本轮实现

| 类别 | 源码与可复现观察 | 本轮处理 |
| --- | --- | --- |
| 已有能力 | 当前修订的管理 401 会作废对应授权；迟到旧 401、api-call 内部模型 401 分开处理 | 保留，重新运行连接/响应竞态测试 |
| 已有能力 | 403/429/503 保留材料，退避合并最晚限制期限；失效标记写失败由同协调器补写 | 保留，重新运行退避、磁盘修复与关闭测试 |
| 已有能力 | 30 次连接 GET 不产生探针；12 次同修订迁移只有一次成功；热配置复用实例 | 保留，重新运行源码测试；这些计数不是本轮线上请求计数 |
| 已证实缺陷 | 账号库启动先 `CreateBucketIfNotExists`，丢失 jobs/idempotency/vault/accounts 后可补成空桶 | 启动前验证 schema、HMAC 与全部权威桶，缺失即 `storage_unavailable`，不改原字节 |
| 已证实缺陷 | 账号库与独立登录收据库接受已有零字节文件，bbolt 会将其初始化为新库；曾使用后清空的根也可重新初始化 | 私有 bbolt 打开器用独占创建区分新文件；已有零字节文件拒绝；空根只有未提交过业务的初始事务代次可初始化 |
| 已证实缺陷 | 可选账号批次桶丢失时，启动恢复直接跳过，可能同时丢失跨库未知写入屏障 | 首次验证旧批次命令、活动索引与未知写入关联；保存桶存在标记；后续无需解码全部终态历史即可发现必要保护桶丢失 |
| 已证实缺陷 | `Candidate()` 展示查询持执行全局锁读取 SDK；假 SDK 阻塞时取消等待超过 1 秒 | 捕获任务/候选/修订，锁外读取，锁内复核后返回；取消后的迟到查询返回 conflict；关闭等待该查询租约 |
| 冗余读 | 重登受理已核实 LoginBinding 的主体，随后又在执行锁内 GetByID 获取限流邮箱 | 直接复用已核实主体邮箱；提交阶段的当前策略与身份复核不变 |
| 待测机会 | 账号服务仍加载终态任务；部分安全与上传路径仍有慢 SDK 预检 | 不宣称全部历史内存或全部锁问题已消除；新任务查询和后续压测分别记录 |

回归先观察失败再修改：零字节、缺桶、已使用空根、批次保护丢失测试均在原实现失败；慢候选读测试在原实现因取消被锁阻塞而失败。修改后通过，且假 SDK 的凭证保存次数保持仅初始化夹具的一次。

## 升级、恢复与回滚

本轮存储修复不改变账号 schema 2，不重写任何账号资料、任务、命令指纹、HMAC、设置、原始批次或登录提交收据。唯一新增权威完整性元数据为：

```text
credential-login.db/meta/account_batch_buckets_v1
  none                  尚无账号批次桶
  account-batches-v1    批次及 active 子桶必须存在
  unconfirmed-conversions  另要求未知转换保护子桶存在
```

旧卷首次建立标记前扫描既有批次关联；若缺证据，整个事务回滚，不用空桶修复。已持标记的重开仅检查必要桶。旧二进制可能新增后续保护桶，新版会重新核实后采用；不能从一个更晚的标记降级到更早布局。任务中心的派生 `task_projection_v1` 另见任务查询实现文档。

`TestJournalIntegrityAdoptionPreservesSchema2Authority` 使用合成账号、任务、幂等收据、未知转换批次与原 HMAC：十条既有逻辑记录在采用标记及再次打开后字节不变，只多出该 marker。独立 `login-receipts.db` 无布局变化。失败启动用整文件比较确认未改原文件。所有测试仅使用临时目录和合成材料。

| 恢复对象 | 重开策略 | 禁止行为 |
| --- | --- | --- |
| 保存后台授权 | 原卷读取，实例协调器异步只读验证 | 不等待页面 PUT，不向页面返回后台密钥 |
| 网络/503、403、429 | 保留材料并按期限重试读取 | 不当作管理密钥失效 |
| 明确当前管理 401 | 内存停用，保存无密钥失效标记；写失败继续同修订补写 | 旧请求不能清除新修订 |
| 已批准周期任务 | 重读当前许可，合并漏检，按持久周期与已受理成员去重 | 不新增自动化许可、不补跑风暴 |
| 历史 queued/running 登录或模型任务 | 保留中断证据；原 ID 可查 | 不重做外部调用 |
| 可能已提交的外部写入 | 按同条目、同命令收据只读核对 | 不用重复写入确认结果 |
| reset-2FA/logout-all | 已确认材料本地保存，未知持续隔离 | 不因巡检、重启或本地完成重发远端变更 |
| 零字节、缺桶或坏权威记录 | 拒绝服务启动，保全原卷，恢复完整匹配冷备 | 不补空桶、不重建为空历史、不按 404 推导未受理 |

停机前核实活动任务及既有调度，备份整个数据卷与原动态库。仅替换二进制不会恢复丢失证据；回退也不能用旧库覆盖升级后已有外部副作用的状态。CPA 仍缺少跨进程原子条件启停/删除；SDK 仍无法保证取消所有已发出的调用。此次候选查询优化只解除插件执行锁，不赋予 SDK 新的取消能力。

## 本轮可复现验证

在仓库 `plugin/` 目录运行：

```sh
go test ./quality -run 'Test(Management|Connection|.*Command|.*Store|.*Lifecycle)' -count=1
go test ./login/... -count=1
go test -race ./login ./login/account ./quality ./cmd/model-quality -run 'Test(Journal|AccountBatchStore|ReceiptStore|SlowCandidateRead|Management|Connection|.*Runtime|.*Reload|.*Command|BatchRepair)' -count=1
go vet ./login/... ./internal/privatebolt
go test ./login -run '^$' -bench BenchmarkInspectionSettingsLock -benchtime=10x -count=1
go test ../scripts/inspect_background.go ../scripts/inspect_background_test.go -count=1
go test ../scripts/inspect_upgrade_store.go ../scripts/inspect_upgrade_store_test.go -count=1
```

本轮结果：账号各包全量测试通过；上述竞态与 vet 通过。Apple M6、darwin/arm64 下既有巡检设置锁基准 10 次样本为 24.38 ms/op、2 次 SDK list/op、设置等待均值 695.6 ns/op；它是当前合成场景测量，没有修改前同环境对照，不能据此给出提升比例。候选取消测试另证明 SDK 显式保持阻塞时取消可完成，并拒绝取消后的迟到结果。

部署工具复核补充：后台快照检查验证 bbolt 结构、核心权威桶、HMAC、批次与命令关联；待确认账号命令阻止判定空闲。升级比较只允许新增派生索引及上面的 marker，既有 key/value 和桶 sequence 必须保留。测试及日志位于 `artifacts/optimization-2026-11-28/lifecycle/`。这些工具不会打印数据库键值、账号身份或配置秘密，也不执行 SDK 或网络写入。

## 任务查询独立复核

复核了质量/账号投影、同事务更新、保留期与删除路径、派生索引重建、详情分页、错误隔离及工作区深链。确认查询没有 SDK 调用或业务写入；删除的源记录不会继续通过旧索引被发现；列表不携带题面、答案、日志、OAuth 内容或转换原文；执行失败与质量答错分别计数。

复核发现并由任务查询实现修正了两处状态分类：实际等待人工确认的 `awaiting_commit` 需进入待处理列表并标注等待输入；`disable_pending`、`delete_pending`、`restore_pending` 是仍在执行的持久写入意图，不能列入已结束任务。后者继续保留结果未确认语义，重启后的 `attention` 则保持需核对但不执行。

独立针对性回归 `go test ./taskquery ./login ./quality -run 'Test(Cursor|ActiveAttention|Task|AccountTask|DiscoveredBatch)' -count=1` 及 `go vet ./taskquery` 通过；日志为 `lifecycle/task-independent-review.log`。任务查询作者另运行了两处修正后的竞态用例。部署脚本的原子替换目录 fsync 与备份 inventory 重名检查也已复核，脚本通过 Python 编译检查；此处仍不代替实际部署结果。
