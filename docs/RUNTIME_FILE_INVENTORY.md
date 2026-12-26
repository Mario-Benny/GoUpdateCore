# Runtime files · 1.1.0

The default root is GoUpdateCore under the user configuration directory. Use --data-root to isolate instances. init creates data/userdata.json, data/coredata.json and download/temp without resetting existing files.

| Path | Lifecycle |
| --- | --- |
| download/ | Default output. Existing files are never replaced. |
| download/.download.lock | Fail-fast process lock shared by download and clean |
| download/.state.lock | Short state transactions with a five-second acquisition limit |
| download/state.json | Schema 2 state replaced via a temporary file. Corrupt JSON is quarantined with a timestamp. A new task supersedes stale running state. |
| download/temp/task_<id>/ | resume.json (schema 1), part_00 through part_63 and merged.tmp. A known length, matching identity, partition count and ETag are required for reuse. Streams restart. |
| .goupdate-logs.lock | Shared log pruning lock, created on demand |
| logs/ | On-demand session and task CSV files. See [logging](LOGGING_SPEC.md). |

The known-size preflight budgets two file lengths in cache and one at the destination. Space can change after a check. The core links verified bytes when possible. Cross-volume transfers stage a verified copy in the destination directory. If a destination link fails, Windows tries MoveFileExW without replacement. FAT32 and exFAT have not been tested on physical media. On Linux and macOS, lack of destination hard links stops publication safely. Plain rename could overwrite a concurrent file. Keep the working directory private and free of links. Destination paths may be absolute or relative to the data root. Reserve data, logs and download/temp for the core.

Use clean --dry-run to inspect candidates. clean removes invalid temporary tasks and finished or corrupt state. clean --all additionally discards eligible resumable data and state. Unknown entries, unsupported state versions and I/O errors stop cleanup. A stale running snapshot with no lock owner appears as interrupted in get_status. Session logs have separate management. No old directory migration runs.
