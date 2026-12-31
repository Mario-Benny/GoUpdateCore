# Runtime files · 1.2.0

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
| download/state.json | Schema 2. Corrupt JSON is quarantined with a timestamp. A new task supersedes stale running state. |
| download/temp/task_<id>/ | resume.json, part_00.part through part_63.part and merged.tmp. Resume requires matching size, identity, part layout and strong ETag. Unknown-length streams restart. |
| logs/ | Optional process-local UTF-8 text log. See [LOG specification](LOGGING_SPEC.md). |

The Range engine budgets missing bytes plus one merged file. An unknown-length stream checks remaining space as it writes. The platform moves the checked staged file into download in one atomic no-overwrite operation. Keep the runtime tree private, writable and on a single filesystem. Directory symlinks and Windows reparse points are rejected. Unsupported filesystems return an explicit error.

Use clean --dry-run to inspect cleanup. clean --all includes eligible resumable data, state quarantines and state-write remnants. Filenames reserved for these files cannot be used for outputs. Completed downloads stay in download. After a successful move, state or cache cleanup failures produce warnings in the result. Start v1.2.0 in a fresh runtime directory if old config or part formats are present. See [configuration](CONFIGURATION.md).
