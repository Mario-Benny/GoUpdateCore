# GoUpdateCore

语言：[English](README.md) | [简体中文](README.zh-CN.md) | [Español](README.es.md)

## 1. 项目介绍

GoUpdateCore v1.0.0 是 Windows amd64 单文件程序，可检查版本、按配置自动检查与下载更新，也可下载通用资源。它支持 HTTP Range 并发连接、基于 ETag 的断点续传、完整文件 SHA-256 校验，以及可选的 Ed25519 清单验签。宿主可通过 CLI 或 JSON Lines IPC 调用，并取得已校验文件的路径和结果。后续操作由宿主决定；核心不负责安装、提权或执行下载文件。

<p align="center"><img src="assets/readme/update-flow.svg" alt="检查、下载、校验，然后向宿主返回文件路径" width="100%"></p>

## 2. 下载与嵌入

v1.0.0 正式程序 GoUpdateCore.exe 及其校验文件 GoUpdateCore.exe.sha256 可从 GitHub Releases 页面获取。在 Windows amd64 上使用 go.mod 指定的 Go 工具链从源码构建：

~~~powershell
go test ./...
.\scripts\build_windows.ps1
.\GoUpdateCore.exe version
~~~

宿主可逐条调用 CLI，也可启动 JSON Lines IPC 服务：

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

数据根目录用于隔离运行文件；省略该参数时，程序使用当前用户的 Windows 配置目录。init 会补齐缺失设置而不覆盖已有文件。data/userdata.json 保存资源与用户默认参数；data/coredata.json 保存更新策略、下载限制、安全及代理规则。

### 3.2 版本检查

配置当前版本与最新版本来源：手动填写、本地或远程 JSON/TXT，或 GitHub Release 标签。check 使用 SemVer 排序，包括预发布版本。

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

threads 参数表示单文件目标 HTTP 连接数，不是操作系统线程数或并行任务数。默认值为 4；配置上限默认 32，可提高到 64。可选值为 1 至配置上限内的整数。连接越多不保证速度越快。Range 分片依据资源身份和 ETag 续传；服务器不支持 Range 或文件长度未知时降为单连接，小文件也可能减少连接。最终对完整文件执行 SHA-256 校验，也可配置可信的预期摘要。同一数据根目录同时只允许一个活动下载任务。完成后向宿主返回文件路径与校验结果。

## 5. 更多文档

- [配置文档](docs/CONFIGURATION.md) — 字段、版本来源、安全规则及迁移。
- [IPC 协议](docs/IPC_PROTOCOL.md) — JSON Lines 请求与事件。
- [集成指南](docs/INTEGRATION.md) — 宿主生命周期与示例。
- [运行文件](docs/RUNTIME_FILE_INVENTORY.md) — 数据目录和清理。
- [历史设计资料](docs/history/) — 早期 Python 对照记录，非当前规格说明。

采用 [Zlib 许可证](LICENSE)。

