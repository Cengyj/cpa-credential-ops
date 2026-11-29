# Credential Ops 安装

当前命名从 **0.35.0 / UI 15.0.0** 起生效。完整包包含 Go/Sobek 2.3.0 登录引擎，只需安装一个原生库。

## 平台与安装包

- 系统：Linux amd64（x86_64），glibc 2.34 或更高。
- 包名：`credential-ops_0.35.0_linux_amd64.zip`。
- 校验：同一发行版本的 `checksums.txt`。
- ZIP 根目录：唯一动态库 `credential-ops.so`。
- GitHub 自动构建验证宿主：未修改的官方 CPA 8.0.76。

GitHub Actions 的下载是外层 artifact ZIP，需先解压一次，取得上述插件安装 ZIP。不要将外层 artifact 当作插件包提交给 CPA。

## 插件商店

启用 CPA 插件系统，将 `https://raw.githubusercontent.com/Cengyj/cpa-credential-ops/main/registry.json` 添加到第三方插件源并保存。刷新商店，选择 **Credential Ops** 安装，按提示重启。官方安装器会使用 `plugins/<系统>/<架构>/credential-ops-v<版本>.so` 形式的版本化库名；它解析出的 ID 仍为 `credential-ops`。

## 手动安装

1. 下载同一版本的插件 ZIP 和 `checksums.txt`。
2. 解压 ZIP，再运行 `sha256sum -c checksums.txt`。校验文件同时包含 ZIP 和库，二者必须均通过。
3. 停止 CPA，备份现有配置、插件和完整私有数据目录。
4. 把 `credential-ops.so` 放入 CPA 的 `plugins.dir`，合并下列配置；路径替换为部署环境的绝对路径。
5. 启动 CPA，确认插件 ID `credential-ops` 已注册、已启用，显示 **Credential Ops 0.35.0**。

```yaml
plugins:
  enabled: true
  dir: /absolute/path/to/cpa/plugins
  configs:
    credential-ops:
      enabled: true
      data_dir: /absolute/path/to/cpa/credential-ops-data
      scheduling_enabled: false
```

浏览器入口为 `/v0/resource/plugins/credential-ops/index.html`。也可从 CPA 侧栏打开插件，点击「未连接」输入管理密钥。管理业务入口为 `/v0/management/plugins/credential-ops/`，必须通过 CPA 鉴权。

新安装默认使用 `credential-ops-data`。建议始终指定绝对 `data_dir`；目录需可写，私有目录/数据库分别使用 `0700` / `0600` 权限。

## 旧 ID 首次切换

从 `model-quality` 到 `credential-ops` 是一次新 ID 切换，不是原 ID 的自动升级。旧路径、配置键、浏览器存储和环境变量没有兼容别名。先停服备份，将旧库移到所有扫描目录之外，再配置新 ID，避免同时加载两份。

需要保留原业务数据时，管理员应显式指定已核验的完整数据目录或执行受控整体迁移；不能只搬账号库、丢掉命令回执或暂停归属。改名不授权清空历史暂停、重放未决写入或执行真实账号动作。新页面需要重新输入管理密钥。[切换边界](NAMING_CN.md)

## 排查未注册

`model-quality` 或 `credential-ops` 下显示「未注册」意味着未正常完成插件注册，不能仅凭名称判断原因。查看 CPA 插件详情和 `plugin.register failed` / 动态库加载日志，核对系统架构、glibc、文件可读性、配置键、库是否重复及数据目录权限。不要通过删除数据库解决加载失败。

## 源码验证

推送 `main` 自动构建完整 Linux amd64 插件；构建执行 Go/前端测试、官方安装器离线验证和隔离宿主加载/重启。所有验证使用假凭证与假上游，不修改正式 CPA 源码。[构建详情](GITHUB_BUILD_CN.md)
