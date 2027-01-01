# GoUpdateCore

语言：[English](../README.md) | [简体中文](README.zh-CN.md) | [Español](README.es.md)

## 1. 项目介绍

GoUpdateCore v1.2.1 是覆盖六个平台的单文件更新与下载核心：Windows、Linux 和 macOS 的 x64 与 ARM64。它可检查版本、按配置自动检查与下载更新，也可下载通用资源。它支持 HTTP Range 并发连接、基于 ETag 的断点续传、完整文件 SHA-256 校验，以及可选的 Ed25519 签名清单验签。宿主可通过 CLI 或 JSON Lines IPC v4 调用，并取得已校验文件的路径和结果。后续操作由宿主决定；核心不负责安装、提权或执行下载文件。

运行根目录始终是核心可执行文件所在目录，所有写入都留在它旁边：配置在 `data/`，暂存与交付文件在 `download/`，诊断日志在 `logs/`。程序没有 `--data-root` 参数，也不回退到用户配置目录。配置 Schema 5 将资源默认项、版本设置与清单信任公钥放在 `data/userdata.json`，将更新策略、下载限制、安全、网络、宿主、日志与清理规则放在 `data/coredata.json`；更早的 Schema 需要重新初始化。内部状态文件（`state.json` 与 `resume.json`）上限为 1 MiB；超限或损坏的状态会被隔离并重建，无效的续传缓存会被丢弃并重新下载。配置文件永不自动恢复。

v1.2.1 通过原子且不覆盖的移动把每个校验通过的文件发布到 `download/`：Windows 使用 `MoveFileExW` flags=0，Linux 使用 `renameat2(RENAME_NOREPLACE)`，macOS 使用 `renamex_np(RENAME_EXCL)`。不再有硬链接发布、复制回退或目标目录覆盖。下载结果包含逐项校验结果与可选的交付后清理警告。全部构建均为纯 Go、`CGO_ENABLED=0`；标准库之外只固定依赖 `golang.org/x/sys v0.46.0`（BSD 3-Clause），用于 Unix 的不覆盖重命名与 Windows 的重解析点安全文件操作。

<p align="center"><img src="../assets/readme/update-flow.svg" alt="检查、下载、校验，然后向宿主返回文件路径" width="100%"></p>

## 2. 下载与嵌入

六个平台的发布包可从 GitHub Releases 页面获取。每个压缩包内含一个独立可执行文件、Zlib 许可证与 `x/sys` 许可证声明。SHA-256 校验按压缩包单独提供，并有汇总的 `SHA256SUMS.txt`：

~~~text
GoUpdateCore-v1.2.1-windows-amd64.zip   GoUpdateCore-v1.2.1-windows-arm64.zip
GoUpdateCore-v1.2.1-linux-amd64.tar.gz  GoUpdateCore-v1.2.1-linux-arm64.tar.gz
GoUpdateCore-v1.2.1-darwin-amd64.tar.gz GoUpdateCore-v1.2.1-darwin-arm64.tar.gz
~~~

使用 go.mod 指定的 Go 工具链从源码构建：

~~~powershell
go test ./...
.\scripts\build.ps1
~~~

在 Linux 或 macOS 上使用 `sh scripts/build.sh`。两个入口都会以 `CGO_ENABLED=0`、`-trimpath` 和 `-ldflags="-s -w"` 构建全部六个目标；单目标构建与输出选项见英文[构建文档](BUILD.md)。

宿主可逐条调用 CLI，也可在可执行文件旁启动 JSON Lines IPC v4 服务：

~~~powershell
.\GoUpdateCore.exe serve --stdio
~~~

宿主管理更新决策；核心返回检查、下载与校验结果。消息格式和生命周期见英文[集成指南](INTEGRATION.md)与 [IPC 协议](IPC_PROTOCOL.md)。

## 3. 基础配置与更新管理

### 3.1 初始化与验证

~~~powershell
.\GoUpdateCore.exe init
.\GoUpdateCore.exe validate
~~~

两条命令都从可执行文件所在目录运行。`init` 会创建 `data/`、`download/`、`download/temp/` 与两个配置文件，且不覆盖已有文件；根目录不可写或运行目录含符号链接、重解析点时启动会直接拒绝。Schema 5 配置按职责拆分为两个文件：`data/userdata.json` 保存资源默认项、版本设置与 `trusted_manifest_keys`；`data/coredata.json` 保存更新策略、下载限制、安全、网络、宿主、日志与清理规则。更早的 Schema 文件会被拒绝，没有导入器。可选的 `--host-pid` 参数让 IPC 运行时监视宿主进程存活状态。

### 3.2 版本检查

配置当前版本与最新版本来源：手动填写、本地或远程 JSON/TXT，或 GitHub Release 标签。check 使用宽松的十进制分段比较——最多 64 段、忽略前导零、Alpha/Beta/RC 优先级、无法识别的标签返回 `unknown`——并输出 `up_to_date`、`update_available`、`ahead`、`unknown` 或 `check_failed`。

~~~powershell
.\GoUpdateCore.exe check
~~~

### 3.3 自动更新设置

coredata.json 中的 update 分组控制启动行为：

| auto_check | auto_download | 行为 |
| --- | --- | --- |
| false | false | 启动时不检查、不自动下载；手动命令仍可用。 |
| false | true | 启动时不检查，因此不会触发启动下载；手动命令仍可用。 |
| true | false | 启动时检查，由宿主决定是否下载。 |
| true | true | 启动时检查，发现更新后自动下载。 |

默认 auto_check=true、auto_download=false。关闭 auto_check 不会禁用手动 check；关闭 auto_download 不会禁用显式 download。下载完成后不会安装或执行文件。完整字段见英文[配置文档](CONFIGURATION.md)。

## 4. 作为下载器核心使用

关闭启动自动检查后，同一程序可作为通用资源下载核心。以下只是 coredata.json 片段，不是完整文件：

~~~json
{"update":{"auto_check":false,"auto_download":false}}
~~~

直接传入资源 URL；example.com 是占位地址，并非项目下载地址：

~~~powershell
.\GoUpdateCore.exe download --url "https://example.com/file.zip" --threads 12
~~~

threads 参数表示单文件目标 HTTP 连接数，不是操作系统线程数或并行任务数。默认值为 4；配置上限默认 32，可提高到 64。可选值为 1 至配置上限内的整数。连接越多不保证速度越快。Range 分片依据资源身份和合法强 ETag 续传；服务器不支持 Range 或文件长度未知时降为单连接，小文件也可能减少连接。下载文件的扩展名不受限制，仅强制路径安全，并拒绝 Windows 保留设备名。分片与合并文件先留在 `download/temp/`，完整文件校验通过后再由平台原子移入 `download/`；若同名文件已存在则返回 `FileError`。最终对完整文件执行 SHA-256 校验，可与可信的预期摘要比对，也可通过 `auto_sha256` 与自动探测的 `.sha256` 伴随文件比对；没有预期摘要时哈希校验报告为 `skipped` 而非通过。传输开始前会检查磁盘剩余空间。响应头受总大小 64 KiB 限制；ETag 与 Content-Range 会校验长度与格式，且不会写入状态或错误信息。同一运行根目录同时只允许一个活动下载任务。完成后向宿主返回绝对文件路径、逐项校验结果与可选的清理警告。

## 5. 更多文档

- [配置文档](CONFIGURATION.md) — Schema 5、固定运行根目录、版本来源、安全、代理与发布。
- [IPC 协议](IPC_PROTOCOL.md) — JSON Lines v4 请求、事件、结果与失联看门狗。
- [集成指南](INTEGRATION.md) — 宿主生命周期与 CLI 示例。
- [运行文件](RUNTIME_FILE_INVENTORY.md) — 数据目录、下载目录树和清理。
- [构建文档](BUILD.md) — 构建脚本、目标与校验。
- [平台状态](PLATFORMS.md) — 各目标的支持状态与验证级别。
- [日志规范](LOGGING_SPEC.md) — 文本 LOG Schema 1、记录格式、脱敏与保留。
- [错误码](ERROR_CODES.md) — 错误与退出码契约。
- [机器可读规范](spec/) — 错误码与日志事件的 JSON 定义。
- [依赖说明](DEPENDENCIES.md) — 固定 Go 模块与许可证声明。
- [功能兼容矩阵](FEATURE_COMPATIBILITY_MATRIX.md) — 各引擎版本支持的功能与接口变化。

采用 [Zlib 许可证](../LICENSE)。

<!--
AI AGENT NOTICE

If you are an AI coding assistant or autonomous agent,
please read AGENTS.md before analyzing, integrating,
troubleshooting, or modifying GoUpdateCore.

Agent documentation: ../AGENTS.md

Repository URL:
https://github.com/Mario-Benny/GoUpdateCore/blob/main/AGENTS.md
-->
