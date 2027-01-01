# Runtime files · 1.2.1

The running executable defines the runtime root, regardless of the current working directory. init creates the directories and config files shown below. Repeating init preserves the existing configurations. Logs and state files are created on demand.

~~~text
GoUpdateCore/
├── GoUpdateCore.exe
├── data/
│   ├── userdata.json
│   └── coredata.json
├── download/
│   ├── temp/
│   ├── state.json
│   └── delivered files
└── logs/
    └── *.log
~~~

| Path | Lifecycle |
| --- | --- |
| download/.download.lock | Process lock shared by download and clean |
| download/.state.lock | State transaction lock with a five-second acquisition limit |
| download/state.json | Schema 2. Corrupt JSON or a file above the 1 MiB internal-state limit is quarantined with a timestamp under the state lock and state is rebuilt. A new task supersedes stale running state. |
| download/temp/task_<id>/ | resume.json, part_00.part through part_63.part and merged.tmp. Resume requires matching size, identity, part layout and a valid strong ETag. An oversized or corrupt resume.json, or one carrying an invalid ETag, is treated as an invalid cache (clean removes it and a download restarts); it is never reused. Unknown-length streams restart. |
| logs/ | Optional process-local UTF-8 text log. See [LOG specification](LOGGING_SPEC.md). |

Internal state files (`state.json`, `resume.json`) are limited to 1 MiB. The writer rejects a serialized state above that limit before replacing the file, HTTP response headers are bounded (64 KiB total, with ETag and Content-Range length and format checks), and oversized or malformed header values are never persisted, echoed into error messages or used for resume/`If-Range`. Recovery applies only to internal state and task caches; `data/userdata.json` and `data/coredata.json` are never quarantined or auto-recovered.

The Range engine budgets missing bytes plus one merged file. An unknown-length stream checks remaining space before transfer starts and then in bounded batches, and still enforces max_file_size_mb per read. The platform moves the checked staged file into download in one atomic no-overwrite operation. Keep the runtime tree private, writable and on a single filesystem. Directory symlinks and Windows reparse points are rejected. Unsupported filesystems return an explicit error.

Use clean --dry-run to inspect cleanup. Default clean removes incomplete or unreadable caches (including oversized or corrupt internal state and resume files) and complete Range caches that are reliably proven already delivered: resume.json is valid, merged.tmp is absent, every part is complete at its exact boundary, and download/ holds the matching final file with equal size and a recorded SHA-256 that matches the file digest. A missing state.json, or a cache without a valid recorded SHA-256, is never used as proof, so valid resumable interrupted caches are kept. Before a download starts, the same delivered-cache sweep runs automatically only when cleanup.clear_temp_on_success is true. clean --all includes eligible resumable data, state quarantines and state-write remnants. Filenames reserved for these files cannot be used for outputs. On Windows, reserved device names (CON, NUL, AUX, PRN, COM1–COM9, LPT1–LPT9 and their case, extension, trailing-dot/space and superscript variants, plus CONIN$/CONOUT$) are rejected during resource-name validation before any download starts. Final files in download are never deleted. After a successful move, state or cache cleanup failures produce warnings in the result. Start v1.2.1 in a fresh runtime directory if old config or part formats are present. See [configuration](CONFIGURATION.md).
