# Interface changes in GoUpdateCore 1.2.1

See [configuration](CONFIGURATION.md) and [IPC](IPC_PROTOCOL.md) for the current contract.

| Area | Current interface | Integration action |
| --- | --- | --- |
| Runtime root | Fixed to the executable's directory (`data/`, `download/`, `logs/`); no `--data-root` and no AppData fallback | Place the core in a private writable directory; do not rely on the caller's working directory. |
| IPC | [JSON Lines v4](IPC_PROTOCOL.md) (`protocol_version` 4, `config_schema` 5, `log_schema` 1); one active check and one active download | Require ready, route by type and seq, handle `Busy` admission rejection, host loss and error objects. |
| Configuration | [Schema 5](CONFIGURATION.md); `trusted_manifest_keys` in `userdata.json`; no destination or directory overrides | Initialize a fresh root and review policy. Earlier schema files are rejected without import. |
| Download | 1–64 target HTTP connections, ETag recovery, entire-file SHA-256, single active task per root; results include verification outcomes and optional cleanup warnings | Read `actual_threads`, `downgrade_reason`, `verification` and `warnings`. Delivered files appear only under `download/`. |
| Publication | Staged file is verified in `download/temp/` and moved atomically without overwrite: `MoveFileExW` flags=0 on Windows, `renameat2(RENAME_NOREPLACE)` on Linux, `renamex_np(RENAME_EXCL)` on macOS via `golang.org/x/sys`; no hard links and no copy fallback | Ensure `download/` is on a single filesystem and has room for the transfer; an existing filename returns `FileError`. |
| Versions | Decimal segments, Alpha, Beta, RC, optional build metadata; regular non-symlink version files | Handle unknown and check_failed separately. |
| Signature | Manifest schema 1, Python-compatible canonical test fixture, Ed25519; trusted keys configured in `userdata.json` | Supply trusted public keys in `trusted_manifest_keys`; a calculated hash alone does not authenticate the source. |
| Diagnostics | [Text LOG schema 1](LOGGING_SPEC.md) + [error codes](ERROR_CODES.md); structured `ready` errors; `ProtocolMismatch`; classified configuration and `version --json` / `get_version` identity | Parse timestamp, level, event, message, detail; use structured error `code`/`category` instead of message matching. |
| Reliability | Delivered-orphan cache cleanup respects `cleanup.clear_temp_on_success`; batched stream space checks; secure part opening; special-purpose IP ranges filtered consistently | Keep `download/` on one filesystem, leave `clear_temp_on_success` configured as intended, and use `allow_private_hosts` only for trusted private environments. |
| Lifecycle | Host owns installation and execution | There is no install command or worker. |
| Platforms | Windows validated natively, Linux/macOS cross-build validated with CGO-free exclusive rename | Native non-Windows validation is still pending. |
