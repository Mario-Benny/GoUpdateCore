# Embedding GoUpdateCore 1.2.1

Place the core executable in a private, writable directory owned by the host application. The runtime root is always the executable's directory; there is no `--data-root` option. Start by running `init`, edit the [two configuration files](CONFIGURATION.md), then validate offline. The executable never installs, elevates, extracts, executes a resource or controls the host lifecycle.

~~~powershell
.\GoUpdateCore.exe version
.\GoUpdateCore.exe version --json
.\GoUpdateCore.exe init
.\GoUpdateCore.exe validate
.\GoUpdateCore.exe check --current-version 1 --latest-version 2
.\GoUpdateCore.exe download --url https://example.com/file.bin --threads 12
.\GoUpdateCore.exe clean --dry-run
.\GoUpdateCore.exe serve --stdio
~~~

Replace the example URL and allow its host before use. `version` prints the short version text; `version --json` returns the same structured identity as IPC `get_version` (engine_name, engine_version, protocol_version, config_schema, log_schema, platform, arch). Task flags include --url, --filename, --asset-pattern, --threads, --current-version, --target-version, --expected-sha256, --manifest-url, --latest-version, --version-source, --version-location and --version-json-key. Check and download print JSON to stdout. CLI progress uses stderr. Read [IPC v4](IPC_PROTOCOL.md) for long-lived use. Disable both update switches for a host-driven download workflow.

## Architecture

`main.go` and `ipc.go` dispatch to `version_check.go` and `workflow_v2.go`. `config_v2.go` validates Schema 5; `startup.go` fixes the runtime root beside the executable; `logging.go` implements text LOG schema 1; `diagnostic.go` implements typed error classification. `provider_v2.go` handles GitHub, `resource.go` resolves direct and manifest sources, `proxy.go` applies transport policy including NO_PROXY bypass, `downloader.go` manages Range workers, `stream_download.go` handles unknown lengths, and `publish.go` verifies the staged file and performs the platform no-overwrite move. See [platform status](PLATFORMS.md).

Explicit filename takes priority over Content-Disposition filename* or filename and then the URL basename for direct downloads. Unsafe names are refused. File extensions are unrestricted. A requested connection count describes one HTTP transfer. Small files, unknown lengths, missing Range support or insufficient resource identity can reduce concurrency. More connections may not improve throughput.

See [runtime files](RUNTIME_FILE_INVENTORY.md), [diagnostics](ERROR_CODES.md) and [logs](LOGGING_SPEC.md).
