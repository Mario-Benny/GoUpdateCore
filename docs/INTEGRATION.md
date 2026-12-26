# Embedding GoUpdateCore 1.1.0

Use a private, writable data root per host. Start by running init, edit the [two configuration files](CONFIGURATION.md), then validate offline. The executable never installs, elevates, extracts, executes a resource or controls the host lifecycle.

~~~powershell
.\GoUpdateCore.exe version
.\GoUpdateCore.exe init --data-root .\runtime
.\GoUpdateCore.exe validate --data-root .\runtime
.\GoUpdateCore.exe check --data-root .\runtime --current-version 1 --latest-version 2
.\GoUpdateCore.exe download --data-root .\runtime --url https://example.com/file.bin --threads 12
.\GoUpdateCore.exe clean --data-root .\runtime --dry-run
.\GoUpdateCore.exe serve --stdio --data-root .\runtime
~~~

Replace the example URL and allow its host before use. Task flags include --url, --destination, --filename, --asset-pattern, --threads, --current-version, --target-version, --expected-sha256, --manifest-url, --latest-version, --version-source, --version-location and --version-json-key. Check and download print JSON to stdout. CLI progress uses stderr. Read [IPC v3](IPC_PROTOCOL.md) for long-lived use. Disable both update switches for a host-driven download workflow.

## Architecture

main.go and ipc.go dispatch to version_check.go and workflow_v2.go. The latter filename reflects project history. config_v2.go validates schema 3. provider_v2.go handles GitHub. resource.go resolves direct and manifest sources. proxy.go applies transport policy. downloader.go manages Range workers, stream_download.go handles unknown lengths and publish.go publishes verified data without replacement, using a no-replace move on Windows when destination links fail. Unix destinations require hard links. Platform files isolate process, disk, lock, name and proxy differences. Linux and macOS paths need native validation.

Explicit filename takes priority over Content-Disposition filename* or filename and then the URL basename for direct downloads. Unsafe names are refused. File extensions are unrestricted. A requested connection count describes one HTTP transfer. Small files, unknown lengths, missing Range support or insufficient resource identity can reduce concurrency. More connections may not improve throughput.

See [runtime files](RUNTIME_FILE_INVENTORY.md), [diagnostics](ERROR_CODES.md) and [logs](LOGGING_SPEC.md).
