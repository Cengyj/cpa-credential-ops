# UI 14.1.1：后台任务与原任务恢复

本文记录 2026-11-28 的前端实现和**隔离合成数据**验收。8318 实际实例、原生构建、重启和真实上游结果由本轮主交付报告单独记录；这里的浏览器截图及数字不能替代线上证据。

14.1.1 补齐实际任务详情发现的处置标签，复用现有 `statusLabels`；`not_applicable` 显示“不适用”，未知状态显示待核对。修正后重新通过 Node 59/59、12 项资源检查、任务 UI 8 组行为与 17 个布局；最新合成证据在 `artifacts/optimization-2026-11-28/task-center-14-1-1/`，下文 14.1.0 测量与其余布局证据仍保留原适用范围。

## 实现选择与职责

继续使用随原生插件离线嵌入的 ES modules，新增有 JSDoc 数据契约的 `tasks.js` 和纯计算模块 `run-state.js`。现有 `ManagementClient`、`BrowserAuthorization`、`WorkspaceAdmission`、命令收据与账号工作区已有有效的鉴权代次、读取去重、恢复和取消边界。引入框架或重写这些边界没有得到收益证据，反而会扩大迁移范围。本轮没有增加运行时依赖或 CDN，也没有声称已为整个旧前端完成 checkJs 类型检查。

| 边界 | 当前职责 |
| --- | --- |
| `client.js` / `workspace.js` | 官方管理鉴权、迟到响应代次、GET 去重、浏览器身份和首次有效读取复用；沿用原实现 |
| `tasks.js` | 只读任务列表、筛选、服务端游标、任务摘要与逐项结果、可见性轮询、详情深链；不拥有执行许可或写入逻辑 |
| `run-state.js` | 从已留存的执行状态和时间计算真实结果摘要；不把 completed 推断为答案正确 |
| `app.js` | 原工作区协调、原任务定位、手动测试草稿和原任务配置展示；命令提交继续复用已有收据 |
| `login.js` | 原账号领域详情和操作；新增 `openTask(id)` 让服务器发现的任务进入同一原详情 |
| Go 领域服务与任务查询 | 受理、持久化、执行、权限、恢复和任务权威；任务中心只读取它们的投影 |

调用关系：浏览器身份恢复 → 官方鉴权 → 当前工作区首个有效 GET → 原领域查询或 `/tasks` → 按需读取原任务。已受理业务执行不依赖这条展示链。任务中心没有 POST/PUT/DELETE，也不从 opaque 批次引用推导写入密钥。

## 可见行为

- 按用户后续要求，UI 14.1.2 移除右上角“后台任务”按钮、数量徽标及相关引用和样式；三个原工作区保留。任务页可按 `#tasks` 深链访问，各工作区原有历史入口继续可用；数量仅显示在任务页内。
- 任务中心每次最多请求 30 条，按工作区、类型、状态、来源和文字筛选。翻页不下载全部历史或回答正文。新标签可以从服务器找到历史，不依赖原标签的 sessionStorage。
- `#tasks/<编码引用>` 打开统一摘要；`#manual?run=…`、`#login?job=…`、`#operations?run=…` 和 `#operations?command=…` 定位原领域结果。原来的 `#login/#manual/#operations` 兼容。iframe 内只保存无秘密的工作区/任务引用；显式任务深链不会被另一个待核对命令抢走。
- 任务详情展示执行、答案判定与处置三个独立事实；未知外部结果提示核对。关联执行记录使用已返回的引用链接，不创造子任务。
- 转换批次通过 `/tasks/detail` 的有界 `result_page` 查看逐项上传/已核实存在/失败/未知和已知启用状态。已核实存在表示确认的结果，不归入未知，也不凭此推断重新启用。不显示文件原文、秘密和原写入 command key；没有原始逐项记录时说明只能确认汇总。统一详情不提供不具备权限证据的取消按钮。
- 手动测试左栏明确叫“新测试草稿”。右侧“本次配置 · 只读”打开独立详情弹窗，不挤压回答阅读区。配置是原任务冻结记录，刷新、切回和编辑草稿不会改写它。
- “载入配置编辑”只在内存中填入原对象、模型、题面、样本、思考强度，并保留原请求参数；不会启动新任务。原题面与当前内置题不一致时作为自定义题编辑。缺少完整原绑定时继续要求重新选择当前对象，不猜测身份。
- 执行 completed 且样本 failed 时，首屏显示“已结束 · 1 项失败”。取得回答与答案正确分开。仅根据有效起止时间展示耗时；没有结束时间不编造最终耗时。排队、后台执行与提出取消后尚待上游结束的边界分别说明。
- 账号空库说明插件登录资料和 CPA 已有凭证是不同数据，并直接链接现有凭证测试。不会要求用户先导入密码或 2FA 才能使用 CPA 中已有模型。

## 生命周期与故障

任务中心只在当前、可见、在线且浏览器身份已验证时读取；离开工作区、iframe 隐藏、pagehide 和断网停止展示轮询。旧代次响应不能覆盖新筛选或新身份；局部失败保留已有页面及准确的上次读取时间。新任务详情尚未读取成功时，不使用任务列表时间冒充其缓存结果。隐藏期间选择的原领域深链在可见后继续读取，不提交业务。

首次进入任务列表复用 `/tasks?limit=30` 的鉴权有效读取；直接进入任务详情复用同一个详情 GET。没有配置更改的访问不调用 `PUT/DELETE /connection`。后台密钥和调度器继续由实例拥有。

## 验证结果与复现

本轮修改前运行 `node --test scripts/tests/*.test.cjs` 为 56/56，`verify_manual_progress.cjs` 通过。修改后纯 Node 为 59/59，新增检查 completed 下的失败样本、未判题回答、无效时间和任务深链范围。

| 验证 | 结果 | 命令 / 证据 |
| --- | --- | --- |
| JS 语法和静态资源清单 | 通过；新模块进入 public_assets 与 UI 构建 | `sh scripts/build_ui.sh` |
| 纯函数、客户端、恢复契约 | 59/59 | `node --test scripts/tests/*.test.cjs` |
| 题目绑定和结果展示 | 通过 | `node scripts/test_question_test.mjs` |
| 手动任务受理、丢回执、历史、取消 | 通过 | `node scripts/verify_manual_progress.cjs`、`node scripts/verify_run_receipts.cjs` |
| 原工作区视觉与操作 | 111 个布局、51 张截图通过 | `UI_OUTPUT=artifacts/optimization-2026-11-28/ux-regression node scripts/verify_workspace_ui.cjs` |
| 首次配置、轮换、重建、失效、导航 | 39 个场景通过 | `node scripts/verify_account_startup.cjs` |
| 历史/目录/指标局部失败 | 通过，仅合成 GET | `UI_OUTPUT=artifacts/optimization-2026-11-28/partial-reads node scripts/verify_partial_reads.cjs` |
| 跨源 iframe 隐藏与返回 | 通过，父页面访问抛 SecurityError，hiddenReads=[]，writes=0 | `node scripts/verify_cross_origin_visibility.cjs` |
| 统一任务和详情 | 231 条历史经 8 页读取，无重复；草稿载入、原 ID 刷新、新标签、隐藏/返回、详情失败均为只读 | `node scripts/verify_task_center.cjs`；`artifacts/optimization-2026-11-28/task-center/report.json` |
| 批次逐项结果 | 75 个合成结果以 30/30/15 三页读取；未知警示、启用事实与只读引用独立 | 同上 |

任务专门验收覆盖浅色/白色/深色、1440/1064/768/390/320px、矮视口、合成 CPA iframe、键盘 Enter/Escape 与焦点返回、长对象名和动态保留节点。200% 使用 CSS zoom 做布局检查，**不是自动化操作浏览器原生缩放的证明**。新增任务文字对比度实测最低 5.44:1（浅色辅助文字），三主题均达到 AA 的普通文字门槛；这不是全站无障碍认证。

截图位于 `artifacts/optimization-2026-11-28/task-center/`：`tasks-light-1440.png`、`tasks-light-390.png`、`tasks-dark-320.png`、`tasks-iframe-1064.png`、`frozen-config-320.png`、`batch-results-390.png` 等。均为合成账号/任务和故障，不含真实账号秘密。

## 可复现的同基线测量

`node scripts/benchmark_service_ui.cjs` 用同一当前内存夹具、同一 Chromium、隔离新浏览器上下文和已保存后台授权，比较初始十资源字节完全匹配的 `artifacts/codex-route-policy-0.32.4/context-local-final/plugin/ui` 与本轮 UI。每工作区 5 次，不混用更老 Git 版本的夹具。报告：`artifacts/optimization-2026-11-28/ui-benchmark.json`。

| 工作区 | 首个可用内容中位数：前 → 后 | 初次 GET：前 → 后 | 刷新 GET：前 → 后 | 单次约 5 秒空闲窗口 GET：前 → 后 |
| --- | --- | --- | --- | --- |
| 账号 | 92 → 86 ms | 7 → 7 | 6 → 6 | 6 → 6 |
| 手动测试 | 62 → 64 ms | 4 → 4 | 3 → 3 | 0 → 0 |
| 质量运维 | 69 → 68 ms | 8 → 8 | 7 → 7 | 0 → 0 |

这些小样本本机时间差属于正常噪声，不宣称普遍加速。证据表明新增任务发现能力没有给原三个工作区增加 GET。任务中心新路径首个可用内容约 58–67 ms、只需一条列表 GET，是独立合成测量，没有旧版相同功能可比较。账号空闲读取仍有优化空间；本轮没有隐藏该成本，也没有把前端分页的改进说成所有旧目录轮询都已优化。

后台存储、RSS、锁等待、线程/连接退出、实际 CPA 8.1.4 和真实 OAuth/供应商调用不由本前端报告证明，见本轮主报告及后端任务查询报告。
