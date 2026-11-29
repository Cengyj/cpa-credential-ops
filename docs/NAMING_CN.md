# Credential Ops 命名规范

2026-11-29 用户明确要求统一名称，不保留旧命名兼容。从插件 0.35.0、UI 15.0.0 起采用下列约定。

| 用途 | 名称 |
| --- | --- |
| 产品与菜单 | `Credential Ops` |
| CPA 插件 ID | `credential-ops` |
| Linux 动态库 | `credential-ops.so` |
| 官方商店落盘 | `credential-ops-v0.35.0.so` |
| Linux amd64 安装包 | `credential-ops_0.35.0_linux_amd64.zip` |
| GitHub 校验附件 | `checksums.txt` |
| 配置键 | `plugins.configs.credential-ops` |
| 默认数据目录 | `credential-ops-data` |
| 管理 API | `/v0/management/plugins/credential-ops/` |
| 静态资源 | `/v0/resource/plugins/credential-ops/` |
| 后台地址环境变量 | `CREDENTIAL_OPS_CPA_URL` |
| 显式后台密钥环境变量 | `CREDENTIAL_OPS_MANAGEMENT_KEY` |
| Go 插件模块 | `github.com/Cengyj/cpa-credential-ops/plugin` |
| Go 登录模块 | `github.com/Cengyj/cpa-credential-ops/login-runtime-go` |

## 官方规则依据

未修改的 CPA 8.0.76 中，`internal/pluginhost/platform.go` 按库文件名推导 ID，允许字母、数字、点、下划线和短横线。`sdk/pluginapi.Metadata.Name` 是人类可读名称，机器 ID 使用无空格的小写标识。

`internal/pluginstore/github.go` 的 `ArchiveName` 要求 `<id>_<version>_<goos>_<goarch>.zip`，`SelectReleaseAssets` 同时选择 `checksums.txt`。`internal/pluginstore/install.go` 要求 ZIP 根目录只有一个匹配 ID 的目标动态库，再以版本化库名落盘。插件继续导出官方 ABI 入口 `cliproxy_plugin_init`，不能用产品名替换 ABI。

内嵌登录引擎为 2.3.0，进程所有权和确认管道使用 `CREDENTIAL_OPS_LOGIN_*` 环境变量；插件拒绝无法理解这些标识的旧引擎清单。

## 首次切换

新版不注册 `model-quality` 路由、配置、浏览器键或环境变量别名，也不自动迁移旧目录。普通更新工具只服务已使用新 ID 的安装；发现旧 ID 或并存的旧数据目录时拒绝猜测迁移。

保留旧实例数据需要停服、完整备份、移出旧动态库、显式配置新 ID 和数据目录。质量库、账号库、幂等回执、管理授权、安全隔离记录及内嵌运行时必须作为完整状态保全。历史暂停 intent 的原 owner 按原值读取；没有 intent 的记录不推定属于新插件，继续阻止有关执行及释放。

旧命名可以出现在历史报告、只读宿主基线、保护旧私有目录的排除规则，以及验证历史归属的测试中。这些不是兼容入口。历史版本链接和实际基线文件名保持真实，不将旧包伪称为新 ID 的安装包。
