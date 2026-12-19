# Credential Ops

Credential Ops 是官方 CLIProxyAPI 的独立原生插件，通过公开 SDK 提供账号登录、凭证管理、智商测试与定时质量运维。[CLIProxyAPI](https://github.com/router-for-me/CLIProxyAPI) · [English](README.md) · [版本下载](https://github.com/Cengyj/cpa-credential-ops/releases)

CPA 商店当前版本为 **插件 0.35.9 / UI 15.2.7 / Go＋Sobek 2.3.0**。

## 统一命名

显示名称为 **Credential Ops**，机器标识统一为 **`credential-ops`**：动态库、CPA 配置键、管理与静态资源路径、浏览器存储及安装包全部采用同一标识。Go module 使用当前 GitHub 仓库路径。

完整发行包仅构建 **Linux amd64（x86_64），要求 glibc 2.34+**，包含账号管理和内嵌 Go/Sobek 登录引擎。GitHub 验证基线为未修改的官方 CPA **8.0.76**。本机曾使用的 CPA 8.1.4 fork 属于另外记录的验收基线。

## 安装

在 CPA 中启用插件系统，将下面地址添加到「第三方插件源」，保存后刷新插件商店，选择 **Credential Ops** 安装。根据 CPA 提示重启。

```text
https://raw.githubusercontent.com/Cengyj/cpa-credential-ops/main/registry.json
```

手动安装时，从[版本页面](https://github.com/Cengyj/cpa-credential-ops/releases)下载 `credential-ops_0.35.9_linux_amd64.zip` 和 `checksums.txt`。校验后停止 CPA，将 ZIP 中唯一的 `credential-ops.so` 放入 `plugins.dir`，启用 `plugins.configs.credential-ops`，设置独立可写的绝对 `data_dir`，再启动 CPA。无需额外安装 Node、浏览器或登录 helper。[完整安装说明](docs/INSTALL_CN.md)

0.35.0 启用新插件 ID，**不注册旧 `model-quality` 别名，也不读取旧浏览器键**。旧实例首次切换应停服备份完整私有目录，将旧库移出所有插件扫描目录，再配置新 ID；不自动删除、合并或迁移旧数据。已有独立质量暂停归属及不确定操作回执仍保留限制。[命名规范与首次切换](docs/NAMING_CN.md)

打开插件后点击「未连接」，输入 CPA 管理密钥。安装、打开页面、连接和保存配置本身不会发起模型调用或账号登录。

## 功能

- 账号管理：密码与 TOTP 登录、凭证转换、显式重置 2FA 和退出设备操作。
- 智商测试支持冻结题目、多样本、原始回答、历史及导出。回答卡片和放大窗口可重播 HTML 或 SVG 原文中的 CSS 与 SVG 动画。[绘图题与作品预览](docs/SUB2API_QUESTION_TEST_CN.md)
- 智商测试界面只列出 Codex OAuth 账户和单条 Codex AI 供应商路由。管理员或质量规则停用后，支持定向测试的对象仍可测试，业务保持停用。[支持范围与操作](docs/UI_CN.md#题目测试)
- 质量运维：OAuth 凭证与 Codex API Key 路由范围、可选定时、独立答错和上游错误策略。
- 在智商测试或质量运维的回答旁点击「原始响应」，可以查看或下载插件收到的正文。解析失败和读取中断时也能核对已收到的内容，页面会标明脱敏与截断。[查看方法](docs/UI_CN.md#查看原始响应) · [留存范围](docs/PERSISTENCE_CN.md#模型响应正文)
- 后台记录：任务历史、幂等回执、并发限制和未知写入不重放。
- 用量统计：按 UTC 日累计调用与 token，不设置插件每日额度；请求输出上限和上游账号配额各自生效。

官方宿主不支持独立质量暂停/释放，插件明确拒绝这些动作；历史暂停记录继续阻止相关执行。CPA 没有原子的条件状态更新/删除 API，插件在写入前后复查，结果未知时不重试。[凭证策略](docs/QUALITY_CREDENTIAL_ACTIONS_CN.md) · [上游错误](docs/QUALITY_UPSTREAM_ERRORS_CN.md) · [API](docs/API_CN.md)

## 构建与验证

`plugin/` 与 `login-runtime-go/` 为独立 Go module。推送 `main` 后，[GitHub Actions](https://github.com/Cengyj/cpa-credential-ops/actions/workflows/build.yml)使用完整 `plugin-artifacts` / `linux/amd64` 构建，测试内嵌引擎，验证官方安装器、插件加载、鉴权、资源及重启。分支编译包位于成功任务的 Artifacts。[GitHub 构建说明](docs/GITHUB_BUILD_CN.md)

开发验证只使用合成凭证和假上游。官方宿主源码不修改，账号数据、管理密钥、运行目录及生成包不进入 Git。历史文档和源码基线保留当时的名称；现行安装和命名以本文及链接规范为准。
