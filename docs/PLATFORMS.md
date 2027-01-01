# GoUpdateCore 1.2.1 platform status

The build host was Windows amd64 with Go 1.27.4. All target programs use CGO_ENABLED=0. See [build instructions and checksums](BUILD.md).

| Target | File | Package | Execution evidence |
| --- | --- | --- | --- |
| windows/amd64 | PE x64 | ZIP | Native tests and smoke test |
| windows/arm64 | PE ARM64 | ZIP | Cross-build and test compilation |
| linux/amd64 | ELF x86-64 | tar.gz | Cross-build and test compilation |
| linux/arm64 | ELF AArch64 | tar.gz | Cross-build and test compilation |
| darwin/amd64 | Mach-O x86-64 | tar.gz | Cross-build and test compilation |
| darwin/arm64 | Mach-O arm64 | tar.gz | Cross-build and test compilation |

Compiling a test binary checks platform-specific references. It does not exercise runtime behavior. The native smoke test uses a local HTTP source and explicit SHA-256. No WSL distribution was available. Test other targets on their corresponding systems before advertising native compatibility.

## Platform boundaries

- Windows uses `LockFileEx`, process handles (`OpenProcess` + `WaitForSingleObject`), `GetDiskFreeSpaceExW`, `MoveFileExW` flags=0, reparse-point-safe part opening through `CreateFile` with `FILE_FLAG_OPEN_REPARSE_POINT`, `GetFileInformationByHandle` and `GetFileType` (from x/sys/windows), and Windows filename rules. Reserved device names (`CON`, `NUL`, `AUX`, `PRN`, `COM1`–`COM9`, `LPT1`–`LPT9`, `CONIN$`, `CONOUT$`, including case, extension, trailing-dot/space and superscript-digit variants) are rejected during resource-name validation. The system proxy resolver checks environment variables and then the current user's Internet Settings, honoring `ProxyOverride`. It does not execute PAC.
- Linux uses `flock`, signal zero for process checks, `statfs`, `renameat2(RENAME_NOREPLACE)` and `O_NOFOLLOW` + `fstat` part validation via the official x/sys bindings, and Unix filename rules. System proxy mode reads environment variables and honors `NO_PROXY`.
- macOS uses `flock`, signal zero, `statfs`, `O_NOFOLLOW` + `fstat` part validation and Unix filename rules. System proxy mode reads environment variables and honors `NO_PROXY`. `renamex_np(RENAME_EXCL)` uses x/sys without cgo. Native macOS execution remains unverified.
- All platforms open part files without following links and without truncating first; file type, link count and reparse-point checks run on the opened handle before an explicit handle truncation. Internal state files are read through a read-only, no-follow, handle-validated path. Rejected targets are never truncated or modified.
- Use a private, writable runtime directory beside the executable. The core publishes in one same-filesystem move and protects existing filenames. Filesystems that lack the exclusive rename primitive return FileError. Physical FAT32 and exFAT devices were not tested.
- Check locking and available-space behavior on the target filesystem. Network shares, removable media, PID reuse, system restrictions on executable downloads and host-specific signing requirements need separate validation. No publisher signing or notarization was performed.

The program does not install, extract or execute downloads. The host controls subsequent actions. See [integration](INTEGRATION.md) and [runtime files](RUNTIME_FILE_INVENTORY.md).
