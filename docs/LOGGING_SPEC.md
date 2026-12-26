# CSV diagnostics · schema 1

Each session uses a 32-digit hex ID (eight PID digits followed by 24 random digits). Files in logs are named core_<session>_runtime.csv or core_<session>_<task>.csv. Rotation inserts .1, .2 and so on before .csv. max_files counts the active file and rotations per series. Default 5 files of 10 MiB each. A global cap max_total_mb defaults to 100 MiB (1–10240). When exceeded, the oldest inactive core_<session>_<series>.csv files are removed across sessions; files actively written by this process and files with other names are never deleted. The root .goupdate-logs.lock serializes pruning across processes. Only single-link regular files with the exact naming convention and CSV header qualify. Live peer sessions are protected conservatively, including rotations. PID reuse or an inaccessible process can delay reclamation. Use a private root. If active logs alone exceed the cap, no active file is removed and log_retention_exceeded is recorded at most once per minute. Retention does not delete unrelated sessions unless the global cap requires it. Download completion normally clears the matching task series. Failure and cancellation retain it unless configured otherwise.

The writer keeps a 512-slot normal queue and a 64-slot urgent queue for ERROR, FATAL and terminal task events. Routine records can be dropped when the normal queue fills. Urgent records can use the reserve. The next successful file write reports queue losses and failed writes separately in log_diagnostics_lost.detail. A failed notice carries the counts forward. Console delivery is best effort. Absolute zero loss is not guaranteed under disk failure or process termination.

UTF-8 CSV with LF and one header per file. Parse using encoding/csv or another CSV parser supporting embedded newlines and doubled quotes. Empty cells mean unavailable. Zero means a measured zero. Treat every cell as untrusted text. Do not evaluate formulas, run commands or render untrusted markup.

~~~csv
schema_version,timestamp,seq,level,core_version,session_id,task_id,request_id,module,event,code,message,stage,duration_ms,downloaded_bytes,total_bytes,bytes_per_second,eta_seconds,requested_connections,actual_connections,attempt,http_status,retryable,detail
~~~

| Fields | Types and meaning |
| --- | --- |
| schema_version, core_version | Integer format revision and program version string |
| timestamp, seq | UTC RFC 3339 timestamp with nanoseconds, increasing integer per process in writer order. Gaps are possible. |
| level | DEBUG, INFO, WARN, ERROR, FATAL. FATAL itself does not exit. |
| session_id, task_id, request_id | Opaque strings. IDs must not carry secrets. |
| module, event, code | First event component, stable event name, optional [diagnostic code](ERROR_CODES.md) |
| message, detail | Supplemental text. Use code and event for decisions. |
| stage, duration_ms | Stage name, elapsed integer milliseconds |
| downloaded_bytes, total_bytes | Nonnegative integer byte counts when known |
| bytes_per_second, eta_seconds | Decimal rate and estimated remaining seconds |
| requested_connections, actual_connections, attempt | Positive integers for connection targets, effective count and one-based attempt |
| http_status, retryable | HTTP status integer and boolean retry eligibility |

See the [machine-readable schema](spec/log_schema.json). The capacity limit is a soft limit. A busy prune lock defers cleanup to a future write.

## Events

- Process and configuration — core_started, core_stopped, config_loaded, config_invalid, cli_error, internal_panic.
- IPC — ipc_error, host_lost.
- Metadata and transport — check_started, version_compared, proxy_selected, network_request, api_rate_limited, network_retry, signature_checked.
- Transfer — download_requested, download_started, download_connections, download_downgraded, resume_restored, download_progress, download_retrying, download_merging, download_verifying, sha256_checked, publish_completed, download_completed, download_failed, download_paused, download_cancelled. A download_paused checkpoint means a cancellation retained partial Range data eligible for revalidation. The task still ends as cancelled. There is no separate pause command.
- Storage — lock_acquired, lock_releasing, cache_clean_requested, cache_clean_completed, state_recovered, state_error.
- Diagnostics — log_diagnostics_lost (count in detail), log_retention_exceeded (active files exceed max_total_mb).

Progress logging is limited to one sample per second. The asynchronous writer serializes rotation and writes. The bounded queue may discard diagnostics under pressure. Flush waits at most five seconds. Optional stderr receives CSV rows without a header. IPC stdout only carries JSON Lines. URLs and credential-shaped fields are redacted. Logs are diagnostic aids, not a durable transaction journal.
