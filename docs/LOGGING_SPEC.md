# Text LOG specification · schema 1

GoUpdateCore 1.2.0 uses one UTF-8 text log per process in the logs directory beside the executable. There is no 24-field CSV, no rotation, no asynchronous queue and no per-task log file.

## File and record format

Files live in `<runtime-root>/logs/` and are named `YYYYMMDDHHmmssSSS.log` (local time, milliseconds). On an exclusive-create collision the suffix `-1`, `-2`, ... is appended before `.log`. Permissions are 0600. Each record is one UTF-8 line with LF ending:

~~~text
timestamp | level | event | message | detail
~~~

The fifth field and its preceding ` | ` are omitted when detail is empty. `timestamp` uses `2006-01-02T15:04:05.000-07:00` (local time with numeric offset). `level` is fixed by the event code and is one of `INFO`, `WARN`, `ERROR`; callers cannot choose a level. `message` is a fixed English sentence defined by the event. `detail` is optional supplementary text. Unknown event codes are emitted as `ERROR | INTERNAL_ERROR | Internal core error`.

Every emit opens the log, appends and closes it. This keeps writes synchronous and avoids long-lived Windows handles that would block removal or compaction on orderly exit. Console mirroring (when `console_output` is true) and logging failure notices go to stderr; stdout carries only JSON Lines IPC.

## Redaction, escaping and trust

`detail` is sanitized before writing:

- Any text matching `(?i)https?://|socks5://|authorization|bearer |token|password|passwd|secret|api[_-]?key|://|[?&][^=\s]+=` is replaced as a whole with `[redacted]`.
- Otherwise detail is capped at 1024 runes with `...` appended when truncated.
- Invalid UTF-8 is repaired with U+FFFD.
- Backslash becomes `\\`; `|` becomes `\u007c`; LF, CR, TAB, U+2028, U+2029 and other C0/C1 control characters become `\n`, `\r`, `\t`, `\u2028`, `\u2029`, `\uXXXX`.

These rules keep each record on a single physical line and prevent external text from forging fields. Treat every log line as untrusted text; never evaluate formulas, run commands or render untrusted markup.

## Configuration and retention

| Key | Default | Meaning |
| --- | --- | --- |
| enabled | true | When false, no log file is created. |
| delete_on_success | true | On orderly exit with no WARN/ERROR, remove the log. |
| remove_info_on_failure | true | On orderly exit with WARN/ERROR, drop INFO lines and keep WARN/ERROR. |
| record_heartbeat | true | When false, `HEARTBEAT_RECEIVED` and `HEARTBEAT_SENT` are not emitted. |
| console_output | false | Mirror every record to stderr. |

Retention is applied only on orderly exit (`finalizeLogs` / `finalizeLog`). A crash or forced termination leaves the log intact as forensic evidence. Compaction rewrites a synced temporary file in the same directory and atomically replaces the log only on complete success; otherwise the original file is left unchanged. A failed logging attempt reports once to stderr and retries on the next emit without blocking or failing the task.

## Events

The authoritative event table (code, level, fixed message) is [log_schema.json](spec/log_schema.json), generated from the same `logEvents` table used by the core. Groups:

- Process and configuration — `CORE_STARTED`, `CONFIG_LOADED`, `CORE_START_FAILED`, `CONFIG_INVALID`, `CORE_EXITED`, `INVALID_INPUT`, `INTERNAL_ERROR`.
- Host and IPC — `HOST_CONNECTED`, `HOST_DISCONNECTED`, `HOST_LOST`, `HOST_CONNECTION_FAILED`, `HOST_MONITOR_UNAVAILABLE`, `HEARTBEAT_RECEIVED`, `HEARTBEAT_SENT`, `HEARTBEAT_TIMEOUT`.
- Version check — `CHECK_STARTED`, `UPDATE_AVAILABLE`, `NO_UPDATE`, `CHECK_FAILED`, `INVALID_DATA`, `VERSION_UNAVAILABLE`, `VERSION_NOT_COMPARABLE`.
- Download — `DOWNLOAD_STARTED`, `DOWNLOAD_RESUMED`, `DOWNLOAD_PAUSED`, `DOWNLOAD_COMPLETED`, `DOWNLOAD_INTERRUPTED`, `DOWNLOAD_FAILED`, `DOWNLOAD_RETRY`, `CONNECTION_DOWNGRADED`, `API_RATE_LIMITED`, `NETWORK_ERROR`, `PROXY_FAILED`.
- Verification and publication — `VERIFICATION_PASSED`, `VERIFICATION_FAILED`, `SIGNATURE_FAILED`, `DISK_FULL`, `FILE_ERROR`, `TARGET_ALREADY_EXISTS`.
- Storage — `CACHE_CLEANED`, `CLEANUP_FAILED`, `STATE_CORRUPTED`.

LOG events are diagnostic aids, not a durable transaction journal. Use IPC v4 `task_finished` results and structured [error codes](ERROR_CODES.md) for decisions.
