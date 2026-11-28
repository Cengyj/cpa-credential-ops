# Credential Ops 后台服务优化：2026-11-28

本文是本轮实施与验收入口。以用户提供的目标文件为准；旧文档中的 8317、8.0.76、仅假上游和历史独立暂停方案不代表本轮部署目标或新增许可。实际目标为现有 `cpa-814-local-cpa-1`，宿主 `127.0.0.1:8318` 映射容器 `8317`，Linux amd64。保留所有宿主参考源码和原数据卷。

最终已部署插件 **0.33.0 / UI 14.1.1 / Go/Sobek 2.2.1**。北京时间 2026-11-28 06:18:53，原容器在最终冷备与替换后恢复运行；随后从 CPA 的鉴权插件列表和实际嵌入页面确认生效。当前宿主是 **`8.1.4-codex-83995b36b030` fork**，不是经本轮证明的官方上游发布构建。没有公开发布 GitHub 版本，也没有更改插件商店条目。

## 开工基线

- Git HEAD：`0b2ffc9e4550ba7cb19c96d1edc81d22d8c4860d`；开工已有 67 个 dirty 路径，均保留。源码和静态资源摘要见 `artifacts/optimization-2026-11-28/baseline.json`。
- 开工实时读取的十项资源全部与工作树相符；目标文件中三项不一致属于较早观察，不能沿用为当前缺陷。静态相符本身不证明原生后端相符。
- 已有 Chrome 标签可进入 8318 的 CPA 和插件，无人工重新输入。此项只证明现有浏览器身份可用，不替代浏览器进程重开或容器重启验收。
- 本机 8.1.4 源码的 `68d4037` 是 `chore: establish local baseline` 的本地导入提交，没有 Git remote。2,657 个源文件与用户提供的 ZIP 逐字节相符，详见 `host-patches/local-8.1.4-baseline.json`。该提交与运行镜像标签一致，但不能称为已核验的上游发布提交。GitHub 当前 `v8.1.4` 标签指向另一提交；不据此替换现有宿主。

## 调用与职责

```mermaid
flowchart LR
  Browser[页面：身份恢复、提交、查询] --> Gate[CPA 管理鉴权]
  Gate --> App[插件实例与回调租约]
  App --> Accounts[账号服务：登录、安全、批次]
  App --> Quality[质量引擎：测试、规则、处置]
  App --> Tasks[任务只读投影与分页]
  Tasks --> Accounts
  Tasks --> Quality
  Accounts --> SDK[公共 SDK]
  Quality --> SDK
  Quality --> Connection[共享后台授权与回环客户端]
  Connection --> Management[CPA v8 管理 API]
  Accounts --> AccountDB[(账号库及提交收据)]
  Quality --> QualityDB[(质量库)]
```

| 职责 | 所有者 | 权威数据与恢复边界 |
| --- | --- | --- |
| 浏览器访问 | `client.js` / `workspace.js` | 插件自己的站点存储；每次业务请求仍经 CPA 鉴权，不读取父页面身份 |
| 生命周期 | 原生入口 / `engineRuntime` | 实例配置、回调租约、关闭顺序；普通页面读取不创建另一套后台 |
| 后台授权 | management connection coordinator | 私有 connection 记录及 revision；重启只读验证，临时错误保留材料 |
| 账号命令 | login Service / journal | 原账号库、幂等记录、独立提交收据；未知写入不重放 |
| 模型与规则 | quality Engine / Store | 冻结配置、样本、规则许可、归属与消费记录；执行、质量和处置分别记录 |
| 任务查找 | 新任务查询投影 | 从原记录重建，只读且不签发执行许可；详情仍由原领域提供 |

## 问题与实施顺序

| 优先级 | 分类 | 工作及验证方法 |
| --- | --- | --- |
| P0 | 基线差异 | 源码/dirty、8.1.4 SDK/ABI、原生包与实际资源分别留摘要；完整 amd64 包隔离加载再部署 |
| P0 | 已证实缺陷 | 账号 journal 在检查 schema 前补建桶，可能抹去缺失收据的证据；加入零字节/缺桶/坏记录拒绝启动测试 |
| P0 | 已有能力需保持 | 保存授权、后台调度、原命令核对、401 代次保护、隐藏停读；重跑故障和生命周期验收 |
| P1 | 已证实体验缺口 | 跨领域任务入口、原运行冻结配置与新草稿、完成但样本失败、账号空态；源测试与浏览器流程验证 |
| P1 | 待测性能机会 | 历史扫描排序和正文驻内存；测量摘要分页、列表延迟、首屏和轮询，不凭拆文件声称提速 |

前端保留 ES modules。新任务控制器和运行状态纯函数按职责拆出，以 JSDoc 描述接口；本轮不迁换框架，因为现有身份代次、请求去重与可见性生命周期可复用。所有资源随原生包离线嵌入。

## 宿主兼容性

开工对比的 8.0.76 与本机导入 8.1.4 的 `sdk/pluginabi/types.go`、插件 management 分发和 host callbacks 相同。SDK types 增加执行器归属及拦截字段，未提供绕过 CPA 管理鉴权的插件会话。8.1.4 的 `pluginManagementNoRoute` 仍先执行管理 Middleware；该层接受管理密钥，不接受插件自签 Cookie。ManagementResponse 仍缓冲返回，因此采用鉴权轮询。

部署前发现用户环境中的镜像已更新，原脚本在停机前拒绝旧镜像条件，未修改数据卷。重新核实同一容器名、8318→8317、单一 `/data` 挂载、amd64 和插件支持后，以当前干净源码 `/Users/ceng/Downloads/CLIProxyAPI-device-fingerprint` 建立独立基线：提交 `83995b36b030b651c990c804d6f4bc146f4a52b9`，2,743 个源文件逐项摘要；来源见 [current-8318-source-baseline.json](../host-patches/current-8318-source-baseline.json)。没有编辑或格式化宿主源码。旧 68d4037 包和旧原生报告保留为历史证据，未用于这次最终部署。

当前镜像固定为 `ghcr.io/cengyj/cli-proxy-api@sha256:2e36c98879808f2179909b3185a3360cbb6c9d1fd236346b905776d2a9c2ec27`。隔离验证和部署工具同时验证镜像摘要解析出的实际 image ID、架构、源码提交、基线摘要及完整包标志，拒绝仅版本号相同的旧包。插件仍只用公共 SDK 与既有管理通道；未修改 CPA。

## 验收记录

| 层次 | 结果与边界 | 证据 |
| --- | --- | --- |
| 插件源码 | 全模块竞态测试、适用 vet 与 host OAuth 构建通过；任务索引、损坏存储拒绝启动、慢 SDK 与取消冲突均有针对性回归 | `artifacts/optimization-2026-11-28/plugin-race-final.log`、`plugin-vet-final.log`、`projection-final-race.log`、`lifecycle/`；[生命周期复核](LIFECYCLE_REVIEW_2026_11_28_CN.md) |
| Go/Sobek | 运行时竞态与 vet 通过；完整包构建中再次执行运行时测试与无外部解释器自检 | `runtime-race.log`、`runtime-vet.log`、`full-build-8318-final.log` |
| 前端源码 | 最终 Node 59/59；12 项静态资源核对通过 | [UI 说明](UX_IMPLEMENTATION_2026_11_28_CN.md) |
| Python 与部署工具 | 最终全套 58/58，含 16 项本轮镜像/来源校验、空闲阻断、整卷备份与失败回退测试 | `python-final-with-8318.log`；`python3 -m unittest discover -s scripts/tests -p 'test_*.py'` |
| 合成浏览器 | 任务 231 条、8 组行为、17 种布局；另有原工作区 111 个布局和 51 张截图、39 个启动/鉴权场景、局部失败、隐藏和跨源恢复验收 | `task-center-14-1-1/report.json`、`ux-regression/verification.json`、`partial-reads/` |
| 浏览器进程重开夹具 | 两个进程共用同一合成 profile，原任务按原 ID 读取，重开自动 POST=0，后台配置写入=0 | `browser-reopen.json`；不等同真实用户 Chrome 进程重开 |
| 当前宿主完整包 | 最终 0.33.0 / UI 14.1.1 在当前镜像的 `network=none` 隔离副本通过加载和重启；账号运行时、任务查询、匿名拒绝、12 项资源及 ETag 均通过 | [最终原生报告](../artifacts/optimization-2026-11-28/final-native-lifecycle.json) |
| 当前宿主供应商假上游 | 相同 Go 源码的 14.1.0 包在当前镜像验证供应商路径与重启后的 13 条任务；最终差异仅为两份 UI 文件 | `current-native-provider.json`；没有把假凭证写入真实卷 |
| 实际 8318 部署 | 两次受控冷备更新，最终 06:18:53 重启成功；官方鉴权插件列表显示 0.33.0 生效，业务页面显示 UI 14.1.1；资源与最终包一致 | [最终部署报告](../artifacts/optimization-2026-11-28/deployment-8318-final.json) |
| 实际后台与浏览器恢复 | 最终启动后 06:18:55 已有实例后台探测，插件页面首次业务读取为 06:19:39。刷新、CPA 往返、iframe 重建无需再次输入；观察窗口插件写请求=0 | [最终访问计数](../artifacts/optimization-2026-11-28/live-access-after-final-deploy.json) |
| 数据保全 | 原三条质量历史保留，规则/账号/登录任务仍为 0，活动/待确认/已许可定时为 0。原授权修订 `2752639636680473` 保留；CPA 配置、凭证和运行时未改变 | [最终前后对比](../artifacts/optimization-2026-11-28/operational-postdeployment-final.json)、`operational-preflight-current.json`、最终部署报告 |

上线页面的实际行为也逐项核对：新任务入口可找到三条旧历史；手动结果左栏标为“新测试草稿”，右栏为原记录；冻结配置有独立只读弹窗。账号空库仍可进入 CPA 现有凭证测试。现场发现处置详情漏翻译 `not_applicable`，在 UI 14.1.1 修正并重新构建、隔离验证和部署，最终页面显示“不适用”。

源测试和隔离工具使用假数据。真实部署仅更换插件二进制及允许的派生索引/完整性标记，不启动模型、账号登录、reset-2FA、logout-all、处置或定时规则。浏览器普通读取仍需 CPA 管理鉴权；后台保存授权没有回传给浏览器。

### 真实模型记录

沿用目标文件中已执行的两条等价调用，不因验证恢复再提交。部署阶段新增真实模型调用 **0 次**；当前总历史还有一条原有 `deepseek-v4-pro` 失败记录，保留但不冒充本轮成功验收。

| 原运行 ID | 类型 / 模型 | 北京时间与结果 | 解释 |
| --- | --- | --- | --- |
| `c2de788a40a10e78c82545776bdd7626` | OAuth / `gpt-6.2-sol` | 05:01:56→05:03:11，75.05 秒，上游 HTTP 500，用量未知 | 执行失败，质量 unknown；不是模型调用通过。最终页面按原 ID 展示“已结束 · 1 项失败”，刷新后保持相同结果 |
| `a6643ad6abfc9f90984c98a043eb0517` | 支持的 Codex 提供商 / `gpt-6.2-sol` | 05:05:49→05:05:52，2.95 秒，回答 `1591`，已知 4,408 token | 执行成功；自定义题仍为人工未判定，不视为自动质量通过，也不产生处置授权 |

这两条调用发生在优化部署前。它们证明原记录、固定类型与恢复展示；当前镜像下的调用兼容由假上游验证补充，没有新增真实调用结果可外推到全部账号/模型。原 OAuth 绑定目前不可再用时，页面禁用“同配置再测试”，没有选择其他凭证代替原身份。

### 测量与保留限制

[任务查询报告](TASK_QUERY_IMPLEMENTATION_CN.md) 记录完整条件：500 条 × 120 KiB 合成回答下，30 条完整运行响应约 3.72 MB，统一摘要约 17.7 KB；新列表不读取回答或等待领域全局锁。但 500 条规模摘要 p50/p95 为 674/1,214 µs，旧内存 summary 为 302/507 µs，新查询 CPU 更慢，不能声称全面加速。首屏与轮询对比未增加原三工作区的 GET，但小样本耗时差属于噪声。

历史正文仍驻内存，合成 500 条约增加 61.6 MB 堆；本轮未解决此容量问题。把正文与元数据权威分开需要审计全部重写 Run 的路径，不能直接删内存字段造成下一次写入丢答案。仍有部分旧账号轮询及慢 SDK 路径可继续优化。

真实用户 Chrome 进程关闭重开、真实密钥轮换、生产故障注入、原生浏览器 200% 缩放和线上大规模 RSS/吞吐/连接泄漏压测未执行。重开、权限、限流、坏库、未知写入恢复等采用隔离夹具；不能把其结果报告为真实线上故障验收。没有启用原本关闭的调度来制造真实自动化验收。宿主自身刷新时短暂显示登录初始化后自动恢复，未修改 CPA 来掩盖这一过程。

### 截图与流程

实际 CPA 嵌入桌面截图已在本次会话中采集，页面显示三条保留任务、进行中 0、需处理 2。以下可交付图片均来自**合成数据**，分别覆盖桌面、窄屏、CPA iframe 和冻结配置，不能当作真实账号运行证据：

- [桌面任务中心](../artifacts/optimization-2026-11-28/task-center-14-1-1/tasks-light-1440.png)
- [390px 任务中心](../artifacts/optimization-2026-11-28/task-center-14-1-1/tasks-light-390.png)
- [CPA 嵌入布局](../artifacts/optimization-2026-11-28/task-center-14-1-1/tasks-iframe-1064.png)
- [320px 原任务配置](../artifacts/optimization-2026-11-28/task-center-14-1-1/frozen-config-320.png)

14.1.0/14.1.1 的使用流程为：打开 CPA 侧栏 Credential Ops → 后台任务 → 筛选/搜索 → 打开摘要 → 查看原任务与结果。用户随后要求移除右上角多余按钮，UI 14.1.2 已清理该按钮和徽标；任务页保留 `#tasks` 深链，各工作区原有历史入口继续可用。只有显式“载入配置编辑”才把旧配置填入新草稿；它不开始测试。任务中心没有业务写入口。

## 构建、部署与回滚

最终构建清单：[package-8318-final/build-manifest.json](../artifacts/optimization-2026-11-28/package-8318-final/build-manifest.json)。398 项插件/运行时输入仍与工作树一致，2,743 项宿主文件与只读基线一致。使用完整 Docker `plugin-artifacts` 目标、Linux amd64、Go 1.26.11；远程镜像元数据请求停滞后使用本机同摘要镜像 `credential-ops-go:verified` 与现有 Go 模块缓存，不改动宿主镜像。

| 产物 | SHA-256 |
| --- | --- |
| 最终输入清单 | `cb808721672a3e2f2cdff95a3ca2288e045111b6452b627c877be0de2a0e7bbb` |
| `model-quality.so` | `aaf494e470a8a023c40f4d5af51d3d8427a56987e06bb74a95635630163a4a05` |
| `model-quality-v0.33.0-linux-amd64.zip` | `1d6a36e628ce1aa847dd8e26446aaad0bebdbdbf6658d2f4464ebb447d2f313f` |

复现时选择不存在的新输出目录；生成器与部署工具拒绝覆盖已有证据。以下使用新的 `reproduce-8318` 目录，不覆盖本次产物：

```sh
cd /Users/ceng/Downloads/cpa-credential-ops
python3 scripts/prepare_official_context.py artifacts/reproduce-8318/context \
  --host-source /Users/ceng/Downloads/CLIProxyAPI-device-fingerprint \
  --host-baseline host-patches/current-8318-source-baseline.json
docker build --platform linux/amd64 --target plugin-artifacts \
  --build-arg GO_IMAGE=credential-ops-go:verified \
  --build-arg GOPROXY=file:///offline --build-arg GOSUMDB=off \
  --build-context module-downloads=/Users/ceng/go/pkg/mod/cache/download \
  --output type=local,dest=artifacts/reproduce-8318/package artifacts/reproduce-8318/context
python3 scripts/verify_8318_package.py artifacts/reproduce-8318/package artifacts/reproduce-8318/native.json
```

部署命令为 `python3 scripts/update_8318_plugin.py <已验证包目录> <新部署报告路径>`。它检查镜像、架构、端口、完整挂载、配置目录、活动任务与许可；停机后完整冷备并再次检查空闲，然后原子替换动态库、fsync、启动并核对服务资源及数据。出错只回退二进制，不盲目覆盖业务库。备份位于私有目录，不进入源码或发布包：

- 原 0.32.4 的升级前整卷冷备：`/Users/ceng/.local/share/cpa-quality-backups/8318-before-0.33.0-vq8bjduv`。
- 最终 UI 14.1.1 替换前冷备：`/Users/ceng/.local/share/cpa-quality-backups/8318-before-0.33.0-imjmu73e`。

需要回退时，先重新核对活动任务并保全当前整卷，停止同一容器，再从所需冷备取出旧插件二进制，核对 inventory 摘要后原子替换、启动和验收。完整旧卷只可在确认没有升级后外部副作用且所有跨库收据匹配时恢复；不能用旧卷覆盖新状态来“撤销”未知写入。当前源码仍保留未提交改动，没有 reset、覆盖原工作或修改官方只读参考。官方宿主缺少原子条件启停/删除和完整 SDK 取消能力；独立质量暂停/释放仍不支持，历史归属保持保护。
