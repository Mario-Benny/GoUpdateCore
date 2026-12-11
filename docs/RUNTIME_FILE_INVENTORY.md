# v0.2.1 runtime files

The version source and auto-check settings live in the existing `data/userdata.json` and `data/coredata.json`; no new persistent version-check file or service is created. `ready`, check and auto-download notifications exist only on IPC stdout and in the bounded in-process task history. An unknown-length stream uses `download/temp/task_<identity>/part_00` but has no resumable ETag metadata; a retry truncates it and starts from zero. Success cleanup and `clean` continue to follow the rules below.

All paths below are relative to `--data-root` (the user's Windows configuration directory plus `GoUpdateCore` by default).

| Path | Created when | Role |
| --- | --- | --- |
| `data/` | `init` | Configuration directory |
| `data/userdata.json` | `init`, only if missing | User default parameters, schema 2 |
| `data/coredata.json` | `init`, only if missing | Core policy, schema 2 |
| `download/` | `init` or download | Default completed resource directory |
| `download/temp/` | `init` or download | Temporary task directory parent |
| `download/temp/task_<identity>/resume.json` | Active download | Resource identity, ETag and connection count |
| `download/temp/task_<identity>/part_XX` | Active download | Range bytes; valid bytes survive cancellation |
| `download/temp/task_<identity>/merged.tmp` | Merge stage | Complete but unpublished temporary file |
| `download/state.json` | Download start | Current task state; removed after success by default |
| `download/.download.lock` | First download or clean | Windows cross-process single-task lock file |
| `download/.state.lock` | First state transaction | Cross-process state transaction lock file |
| `logs/runtime.jsonl` | First protocol/CLI error | Bounded runtime diagnostics; never IPC stdout |
| `logs/task_<id>.jsonl` | Failed task, or successful task when log retention is enabled | Task log |

`init` does not create `download/state.json`, `logs/`, task directories, part files or empty logs. It repairs missing base directories but never resets existing configuration or parts. A completed file is published under `download/<filename>` by default, or the explicit destination. The final file is never removed by `clean` or automatic temporary cleanup.

`download/task_<identity>/` is the v0.1.0 layout. On a matching download, schema-1 resume metadata, identity, ETag, thread count and part boundaries are checked before the directory is moved to `download/temp/` and its metadata renamed `resume.json`. Unsafe old data stays in place and causes a diagnostic error. The v0.1.0 `data/state.json` install state is not migrated or modified.

`clean --dry-run` lists eligible paths and their bytes without deleting. Plain `clean` removes invalid task cache and completed or corrupt global state. `clean --all` also removes valid task cache, global state and known runtime log files. Both forms take the download lock, refuse competing downloads, reject links in cache paths and leave unknown user files untouched. The `validation/` tree in the source workspace holds tests and historical backups; runtime clean does not access it.
