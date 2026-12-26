# GoUpdateCore

语言：[English](README.md) | [简体中文](README.zh-CN.md) | [Español](README.es.md)

## 1. 项目介绍

GoUpdateCore v1.1.0 是覆盖六个平台的单文件更新与下载核心：Windows、Linux 和 macOS 的 x64 与 ARM64。它可检查版本、按配置自动检查与下载更新，也可下载通用资源。它支持 HTTP Range 并发连接、基于 ETag 的断点续传、完整文件 SHA-256 校验，以及可选的 Ed25519 签名清单验签。宿主可通过 CLI 或 JSON Lines IPC v3 调用，并取得已校验文件的路径和结果。后续操作由宿主决定；核心不负责安装、提权或执行下载文件。

v1.1.0 新增：宿主失联看门狗（心跳超时或宿主退出时取消任务）、带全局容量预算的结构化 CSV 日志、稳定的错误码契约、宽松版本比较、GitHub Release 说明透传，以及 `.sha256` 伴随文件自动探测。全部构建均为纯 Go，`CGO_ENABLED=0`，零第三方模块。

<p align="center"><img src="assets/readme/update-flow.svg" alt="检查、下载、校验，然后向宿主返回文件路径" width="100%"></p>

## 2. 下载与嵌入

六个平台的发布包可从 GitHub Releases 页面获取。每个压缩包内含一个独立可执行文件与 Zlib 许可证；SHA-256 校验按压缩包单独提供，并有汇总的 `SHA256SUMS.txt`：

~~~text
GoUpdateCore-v1.1.0-windows-amd64.zip   GoUpdateCore-v1.1.0-windows-arm64.zip
GoUpdateCore-v1.1.0-linux-amd64.tar.gz  GoUpdateCore-v1.1.0-linux-arm64.tar.gz
GoUpdateCore-v1.1.0-darwin-amd64.tar.gz GoUpdateCore-v1.1.0-darwin-arm64.tar.gz
~~~

使用 go.mod 指定的 Go 工具链从源码构建：

~~~powershell
go test ./...
.\scripts\build.ps1
~~~

在 Linux 或 macOS 上使用 `sh scripts/build.sh`。两个入口都会以 `CGO_ENABLED=0`、`-trimpath` 和 `-ldflags="-s -w"` 构建全部六个目标；单目标构建与输出选项见英文[构建文档](docs/BUILD.md)。

宿主可逐条调用 CLI，也可启动 JSON Lines IPC v3 服务：

~~~powershell
.\GoUpdateCore.exe serve --stdio
~~~

宿主管理更新决策；核心返回检查、下载与校验结果。消息格式和生命周期见英文[集成指南](docs/INTEGRATION.md)与 [IPC 协议](docs/IPC_PROTOCOL.md)。

## 3. 基础配置与更新管理

### 3.1 初始化与验证

~~~powershell
.\GoUpdateCore.exe --data-root "D:\MyApp\Updater" init
.\GoUpdateCore.exe --data-root "D:\MyApp\Updater" validate
~~~

数据根目录用于隔离运行文件；省略该参数时，程序使用当前用户的配置目录。init 会补齐缺失设置而不覆盖已有文件。Schema 3 配置按职责拆分为两个文件：data/userdata.json 保存资源与用户默认参数；data/coredata.json 保存更新策略、下载限制、安全、代理、日志与清理规则。旧 Schema 2 文件会被拒绝，没有导入器。可选的 `--host-pid` 参数让 IPC 运行时监视宿主进程存活状态。

### 3.2 版本检查

配置当前版本与最新版本来源：手动填写、本地或远程 JSON/TXT，或 GitHub Release 标签。check 使用宽松的十进制分段比较——最多 64 段、忽略前导零、Alpha/Beta/RC 优先级、无法识别的标签返回 `unknown`——并输出 `up_to_date`、`update_available`、`ahead`、`unknown` 或 `check_failed`。

~~~powershell
.\GoUpdateCore.exe --data-root "D:\MyApp\Updater" check
~~~

### 3.3 自动更新设置

coredata.json 中的 update 分组控制启动行为：

| auto_check | auto_download | 行为 |
| --- | --- | --- |
| false | false | 启动时不检查、不自动下载；手动命令仍可用。 |
| false | true | 启动时不检查，因此不会触发启动下载；手动命令仍可用。 |
| true | false | 启动时检查，由宿主决定是否下载。 |
| true | true | 启动时检查，发现更新后自动下载。 |

默认 auto_check=true、auto_download=false。关闭 auto_check 不会禁用手动 check；关闭 auto_download 不会禁用显式 download。下载完成后不会安装或执行文件。完整字段见英文[配置文档](docs/CONFIGURATION.md)。

## 4. 作为下载器核心使用

关闭启动自动检查后，同一程序可作为通用资源下载核心。以下只是 coredata.json 片段，不是完整文件：

~~~json
{"update":{"auto_check":false,"auto_download":false}}
~~~

直接传入资源 URL；example.com 是占位地址，并非项目下载地址：

~~~powershell
.\GoUpdateCore.exe download --url "https://example.com/file.zip" --threads 12
~~~

threads 参数表示单文件目标 HTTP 连接数，不是操作系统线程数或并行任务数。默认值为 4；配置上限默认 32，可提高到 64。可选值为 1 至配置上限内的整数。连接越多不保证速度越快。Range 分片依据资源身份和 ETag 续传；服务器不支持 Range 或文件长度未知时降为单连接，小文件也可能减少连接。下载文件的扩展名不受限制，仅强制路径安全。最终对完整文件执行 SHA-256 校验，可与可信的预期摘要比对，也可通过 `auto_sha256` 与自动探测的 `.sha256` 伴随文件比对。传输开始前会检查磁盘剩余空间。同一数据根目录同时只允许一个活动下载任务。完成后向宿主返回文件路径与校验结果。

## 5. 更多文档

- [配置文档](docs/CONFIGURATION.md) — Schema 3、版本来源、安全、代理及迁移。
- [IPC 协议](docs/IPC_PROTOCOL.md) — JSON Lines v3 请求、事件与失联看门狗。
- [集成指南](docs/INTEGRATION.md) — 宿主生命周期与 CLI 示例。
- [运行文件](docs/RUNTIME_FILE_INVENTORY.md) — 数据目录和清理。
- [构建文档](docs/BUILD.md) — 构建脚本、目标与校验。
- [平台状态](docs/PLATFORMS.md) — 各目标的支持状态与验证级别。
- [日志规范](docs/LOGGING_SPEC.md) — CSV Schema 1、轮转与保留。
- [错误码](docs/ERROR_CODES.md) — 错误与退出码契约。
- [机器可读规范](docs/spec/) — 错误码与日志字段的 JSON 定义。
- [功能兼容矩阵](docs/FEATURE_COMPATIBILITY_MATRIX.md) — 各引擎版本支持的功能。
- [Python 核心分析](docs/PYTHON_CORE_ANALYSIS.md) — 与原始 Python 核心的设计对照。
- [历史设计资料](docs/history/) — 早期 Python 对照记录，非当前规格说明。

采用 [Zlib 许可证](LICENSE)。
