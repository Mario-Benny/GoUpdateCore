# Error and exit contract · 1.2.1

IPC errors carry code, category, retryable, http_status (integer or null) and message. A check may return check_failed with an error object. Match code and category rather than localized messages. Classification is driven by typed sentinel errors (`diagnostic`) or the static IPC code table (`diagnosticForCode`); external message text never decides the category.

| Code | Category | Static retryable | Action |
| --- | --- | --- | --- |
| ProtocolMismatch | protocol | false | Use the returned `supported_protocol_version`; automatic downgrade or legacy compatibility is not provided. |
| ConfigNotInitialized | config | false | Run `init` beside the executable. |
| ConfigMissing | config | false | Restore or initialize `data/userdata.json` and `data/coredata.json`; `init` never overwrites existing files. |
| ConfigInvalidJSON | config | false | Fix invalid JSON syntax or a non-object document. |
| ConfigInvalid | config | false | Correct unknown fields, types, ranges, allowed hosts, URLs or cross-field constraints. |
| ConfigSchemaMismatch | config | false | Initialize a fresh runtime directory for schema 5; earlier schemas are rejected without import. |
| ConfigReadFailed | config | false | Inspect permissions, file type, unsafe links and the 1 MiB size limit. |
| ValueError | config | false | Check IPC frame fields, task ID, command parameters or explicit task input constraints. |
| Busy | busy | true | Wait for the active check, download or clean operation to finish. |
| Cancelled | cancelled | false | Check the saved state before resubmitting. |
| NetworkError | network | false | Check DNS, connectivity, proxy, deadlines and TLS. Typed transport errors may be marked retryable dynamically. |
| HTTPError | http | false | Inspect http_status. Retry transient 408, 500, 502, 503 and 504 only within the retry budget. |
| RateLimited | http | true | 429 or 403 with retry or exhausted quota indicators. Honor bounded backoff. |
| VerificationFailed | verification | false | Recheck digest, ETag, Range responses or signed manifest. Do not use an unverified artifact. |
| DiskFull | filesystem | false | Free space on the download volume. |
| FileError | filesystem | false | Inspect permissions, unsafe paths, conflicting outputs, links and filesystem support. |
| Internal | internal | false | Retain diagnostic evidence and restart if needed. |

This version defines no log-only diagnostic codes. Text LOG events carry a fixed level and English message; details may include `code=<v> retryable=<v> message=<v>` derived from the typed error. ProtocolMismatch responses also carry an integer `supported_protocol_version` field; it is absent from other error responses.

Exit codes are 0 for a completed command or orderly IPC shutdown, 1 for CLI runtime failure, 2 for usage or configuration failure, 3 for a busy CLI operation, 4 for IPC host loss. Inspect the JSON result even on exit 0 for check_failed, unknown or a failed automatic transfer. Per-request IPC errors do not terminate a healthy session.

See [machine-readable diagnostic definitions](spec/error_codes.json).
