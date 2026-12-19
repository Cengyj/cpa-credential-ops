# Credential Ops

Credential Ops is a native plugin for the official CLIProxyAPI server. It provides account login, credential management, model evaluation, and scheduled quality operations through CPA's public plugin interface. [CLIProxyAPI](https://github.com/router-for-me/CLIProxyAPI)

[中文说明](README_CN.md) · [Releases](https://github.com/Cengyj/cpa-credential-ops/releases) · [GitHub builds](https://github.com/Cengyj/cpa-credential-ops/actions/workflows/build.yml)

## Current version and naming

The CPA store release is Credential Ops **0.35.8**, with UI **15.2.7** and the embedded Go/Sobek login runtime **2.3.0**. The display name is **Credential Ops** and the native plugin ID is **credential-ops**. Library names, configuration, management/resource paths, browser storage, and package names use this identity. Go modules use the actual repository path.

Release packages target **Linux amd64 (x86_64), glibc 2.34+**. The full package includes the account manager and embedded login runtime. GitHub builds test against unchanged official CPA **8.0.76** source. The separately recorded local CPA 8.1.4 fork is a different acceptance baseline.

## Installation

Enable CPA's plugin system, add `https://raw.githubusercontent.com/Cengyj/cpa-credential-ops/main/registry.json` to **Third-party plugin sources**, save, and refresh the plugin store. Select **Credential Ops** and install the release matching your platform. Restart CPA if prompted.

For a manual install, download `credential-ops_0.35.8_linux_amd64.zip` and `checksums.txt` from the release, verify the checksum, and extract `credential-ops.so` into the configured `plugins.dir` while CPA is stopped. Enable `plugins.configs.credential-ops`, set an absolute writable `data_dir`, and start CPA. The ZIP contains one native library; no separate Node or browser runtime is required. [Installation instructions](docs/INSTALL_CN.md)

Version 0.35.0 introduced the current plugin ID. It does not register the former `model-quality` ID or read its browser keys. Installations using the former ID require an explicit cutover: back up the full private data directory, move the old library outside every plugin scan directory, and configure the new ID. Existing data is never deleted or implicitly merged. Historical pause ownership and uncertain-operation records remain protected. [Naming and cutover](docs/NAMING_CN.md)

Open **Credential Ops** in CPA, select **未连接**, and enter the management key. Installing or opening the plugin does not initiate account login or model calls.

## Features

- Account management with password/TOTP login, credential conversion, and explicit account security actions.
- Manual model tests with frozen questions, multiple answers, history, and exports. Answer cards and enlarged previews can replay CSS and SVG animations from saved HTML or SVG responses. [Drawing question and preview](docs/SUB2API_QUESTION_TEST_CN.md)
- The manual test selector lists only Codex OAuth accounts and individual Codex API key routes. Supported entries can be tested while disabled for business traffic by an operator or quality rule. [Supported targets and testing](docs/UI_CN.md#题目测试)
- Scheduled checks for OAuth credentials and Codex API key routes with separate wrong-answer and upstream-error policies.
- View or download the response received for an individual test or scheduled check, including incomplete streams and parsing errors. The viewer marks redactions and truncation. [Response retention](docs/PERSISTENCE_CN.md#模型响应正文)
- Background task history, durable command receipts, bounded concurrency, and explicit uncertain-write handling.
- UTC daily call and token accounting without plugin-imposed daily quotas. Per-request output limits and upstream quotas still apply.

Independent quality pause/release is unavailable on the unchanged official host. Historical pause ownership remains restrictive. CPA provides no atomic conditional status/delete API; the plugin checks snapshots and does not replay uncertain mutations. [Credential policies](docs/QUALITY_CREDENTIAL_ACTIONS_CN.md) · [Error policies](docs/QUALITY_UPSTREAM_ERRORS_CN.md)

## Development

`plugin/` and `login-runtime-go/` are separate Go modules. Pushes to `main` build the full `plugin-artifacts` Docker target for `linux/amd64`, test the embedded runtime, verify official package installation, and check native loading, authenticated routes, assets, and restart in an isolated CPA. Download the successful run's artifact for a branch build. [Build details](docs/GITHUB_BUILD_CN.md)

Verification uses synthetic credentials and fake upstreams. Host source stays unchanged; private data and generated artifacts are excluded from Git. Historical documents and source baselines retain the names used at the time.
