# GoUpdateCore 1.1.0 platform status

The build host was Windows amd64 with Go 1.27.4. All target programs use CGO_ENABLED=0. See [build instructions and checksums](BUILD.md).

| Target | File | Package | Execution evidence |
| --- | --- | --- | --- |
| windows/amd64 | PE x64 | ZIP | Native tests and release smoke test |
| windows/arm64 | PE ARM64 | ZIP | Cross-build only |
| linux/amd64 | ELF x86-64 | tar.gz | Cross-build only |
| linux/arm64 | ELF AArch64 | tar.gz | Cross-build only |
| darwin/amd64 | Mach-O x86-64 | tar.gz | Cross-build only |
| darwin/arm64 | Mach-O arm64 | tar.gz | Cross-build only |

Compiling a test binary checks platform-specific references. It does not exercise runtime behavior. The native smoke test uses a private data root, local HTTP source and explicit SHA-256. No WSL distribution was available. Test other targets on their corresponding systems before advertising native compatibility.

## Platform boundaries

- Windows uses LockFileEx, process handles, GetDiskFreeSpaceExW and Windows filename rules. The system proxy resolver checks environment variables and then the current user's Internet Settings. It does not execute PAC.
- Linux and macOS use flock, signal zero for process checks, statfs and Unix filename rules. System proxy mode reads environment variables only. The resolver does not apply NO_PROXY. Use direct mode to bypass a proxy.
- Use a private, writable data root. A file is published without replacing an existing destination. A cross-volume copy is staged and verified on the destination volume. Windows can use MoveFileExW without replacement when linking fails. Physical FAT32 and exFAT devices were not tested. Linux and macOS need hard links at the destination and fail closed if publication is unavailable.
- Check locking and available-space behavior on the target filesystem. Network shares, removable media, PID reuse, system restrictions on executable downloads and host-specific signing requirements need separate validation. No publisher signing or notarization was performed.

The program does not install, extract or execute downloads. The host controls subsequent actions. See [integration](INTEGRATION.md) and [runtime files](RUNTIME_FILE_INVENTORY.md).
