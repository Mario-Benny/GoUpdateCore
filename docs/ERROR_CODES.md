# Error and exit contract · 1.1.0

IPC errors carry code, category, retryable, http_status (integer or null) and message. A check may return check_failed with an error object. Match code and category rather than localized messages.

| Code | Category | Action |
| --- | --- | --- |
| ValueError | config | Check frame, types, task ID, URL, configuration and relevant input constraints. |
| Busy | busy | Wait for the current download or clean operation to finish. |
| Cancelled | cancelled | Check the saved state before resubmitting. |
| NetworkError | network | Check DNS, connectivity, proxy, deadlines and TLS. |
| HTTPError | http | Inspect http_status. Retry transient 408, 500, 502, 503 and 504 only within the retry budget. |
| RateLimited | http | 429 or 403 with retry or exhausted quota indicators. Honor backoff. |
| VerificationFailed | verification | Recheck digest, ETag, Range responses or signed manifest. Do not use an unverified artifact. |
| DiskFull | filesystem | Free space on the cache or destination volume. |
| FileError | filesystem | Inspect permissions, unsafe paths, conflicting files and filesystem support. |
| Internal | internal | Retain diagnostic evidence and restart if needed. |

Log-only codes include Retry (backoff), HostLost (session stopped), CorruptState (quarantine), PostPublishState and PostPublishCleanup (output may already exist). Successful events normally have no code.

Exit codes are 0 for a completed command or orderly IPC shutdown, 1 for CLI runtime failure, 2 for usage or configuration failure, 3 for a busy CLI operation, 4 for IPC host loss. Inspect the JSON result even on exit 0 for check_failed, unknown or a failed automatic transfer. Per-request IPC errors do not terminate a healthy session.


See [machine-readable diagnostic definitions](spec/error_codes.json). The log_diagnostics_lost event uses detail without an error code. log_retention_exceeded uses FileError and indicates deferred cleanup, not a transfer failure.
