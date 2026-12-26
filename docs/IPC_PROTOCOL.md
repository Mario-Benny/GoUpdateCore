# JSON Lines IPC v3 · GoUpdateCore 1.1.0

Run serve --stdio with the same data root as init. Read stdout continuously. Each UTF-8 request ends with LF and fits in 1 MiB including LF. A nonempty request_id is limited to 128 bytes. Use unique identifiers without secrets. One example per line follows.

~~~json
{"protocol_version":3,"type":"request","request_id":"a","command":"check","params":{"current_version":"1.0","latest_version":"1.1"}}
{"protocol_version":3,"type":"request","request_id":"b","command":"heartbeat"}
{"protocol_version":3,"type":"request","request_id":"c","command":"shutdown"}
~~~

The ready event contains ready, engine_version, protocol_version, config_schema, log_schema, commands, capabilities and auto_check on success. A failed startup reports ready=false with a reason. Each frame carries increasing seq and protocol_version. Route by type before request_id because events can share the originating ID. Responses carry success and result or a structured [error](ERROR_CODES.md).

| Command | Parameters and result |
| --- | --- |
| get_version | Engine and protocol identity |
| heartbeat | Reset the configured heartbeat watchdog and return alive |
| check, download | [Task fields](CONFIGURATION.md). Receive accepted and task_id before task events. |
| get_status | Current state and a map of tasks including up to 100 terminal records. A persisted running state observed with no lock owner is reported as interrupted. This is a snapshot, not an instruction to resume |
| cancel | task_id. running becomes cancelling until work stops. Finished tasks keep their outcome. |
| clean | Optional all and dry_run booleans. Returns paths and bytes. |
| shutdown | Stop admission, cancel active work, wait for workers and return shutdown_completed, reason, cancelled IDs, retained paths, resumable directories and cleaned paths. |

Events include ready, auto_check_started, version_check_result, auto_download_started, auto_download_skipped, download_connections, download_downgraded, retry, progress, task_finished and shutdown on host loss if writable. Progress is throttled around 150 ms. data contains stage, downloaded_bytes, total_bytes, bytes_per_second, eta_seconds, requested_connections, actual_connections, attempt and an optional downgrade_reason. Unknown measurements may be null or absent. A task ends once as completed, failed or cancelled. A completed check can report check_failed in its result. Link automatic downloads via trigger_check_task_id.

A download result contains path, size, sha256, expected_hash_present, expected_hash_matched, requested_threads, actual_threads and optional downgrade_reason and resume_reset_reason. resource includes hash_source, signature_verified and optional trusted_key_id. Check release metadata includes release_name, release_tag, release_url, published_at, release_notes, notes_format, notes_verified and notes_truncated. Do not execute notes.

Send heartbeat more frequently than host.heartbeat_seconds when enabled. Optional --host-pid explicitly identifies the monitored process. EOF, input failure, stalled or broken stdout, heartbeat expiry and observed process exit trigger cancellation. Recovery and completed files are preserved. Shutdown inventories reflect observed files and bounded history. Delivery cannot be guaranteed after a broken pipe. CLI does not use this watchdog.


A retained Range checkpoint can generate a download_paused CSV row. This does not create another IPC terminal event. Wait for task_finished and check the shutdown summary if the channel remains open.
