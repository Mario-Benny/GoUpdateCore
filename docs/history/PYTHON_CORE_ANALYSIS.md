> Historical reference — not current v1.0.0 specification.
> This document records the early Python comparison and is retained for context only.
> It describes legacy install and IPC behavior that no longer exists in v1.0.0.

# Python core analysis (verified subset)

Source: read-only inspection of the Python reference implementation (`pyproject.toml`, `update_core/version.py`). This document records the inspected implementation, not an assertion of full parity.

| Area | Actual implementation and evidence | Go direction |
|---|---|---|
| CLI | `updater.py`: `check`, `download`, `serve --stdio`; `--check`, `--download`, `--install`, `--threads`, `--current-version`, `--process-id`, `--data-root` | Preserve options and add offline `validate` |
| IPC | `update_core/ipc.py`, `docs/IPC_PROTOCOL.md`: protocol 1; requests include `request_id`, `command`, `params`; responses have `success` and `result` or `error`; progress and `task_finished` events | Bounded JSONL parser, async task map |
| State | `ipc.py`: running, cancelling, cancelled, completed, failed, installing, installer_started, install_failed. Installing is active but cannot be cancelled. Terminal history capped at 50. | Explicit transition table and bounded history |
| Config | `config.py`, `layout.py`, `examples/*.json`: `data/userdata.json`, `data/coredata.json`, `data/state.json`; schema 1 | Strict typed validation and separate Go data root |
| Manifest | `manifest.py`, `signatures.py`: schema 1, channel, version, installer; Ed25519 signs JSON without signature, sorted keys, compact separators, UTF-8 without ASCII escaping | Python-compatible canonicalization and vector tests required |
| GitHub | `providers.py`: latest/tag Release, stable rejects prerelease, unique glob asset and unique SHA sidecar, 403/429 classification | Equivalent independent Go provider |
| Network | `network.py`: HTTPS and host allowlist, each redirect checked, max 5; environment proxy then Windows Internet Settings, PAC without proxy rejected | Per-hop checks, system/custom/direct proxy |
| Download | `downloader.py`: Range segments 1/4/16, ETag, retry, resume, full file hash | Bounded workers and durable identity metadata |
| State persistence | `storage.py`: atomic replacement; cross-process lock for merges; transient IO errors propagate; corrupt JSON quarantined | Versioned state and cross-process lock |
| Install | `workflow.py`, `windows.py`, `ipc.py`: verified EXE under cache; process wait; second digest check; independent self worker; installer_started only means launch requested | Independent worker and secure cache |

Historical fix and issue reports describe repairs to the earlier IPC, state, download ETag, and log-retention defects. Source inspection confirmed the corresponding code paths and found no known blocking defect. This is not a complete historical report or test audit; remaining files require review before a compatibility claim.
