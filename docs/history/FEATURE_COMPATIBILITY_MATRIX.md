> Historical reference — not current v1.0.0 specification.
> This matrix records the early Python comparison and is retained for context only.
> Legacy install and connection-tier entries do not describe v1.0.0 behavior.

# Feature compatibility matrix

| Feature | Python reference | Go implementation | Evidence / gap |
|---|---|---|---|
| CLI and legacy IPC | `updater.py`, `update_core/ipc.py` | check/download/cancel/install/status/shutdown | IPC cancel/shutdown during check tested; complete Python comparison pending |
| Manifest and signature | `manifest.py`, `signatures.py` | Ed25519, SHA-256, canonical JSON | Python-generated fixture bytes/signature matched; arbitrary floats pending |
| GitHub Release | `providers.py` | latest/tag, unique asset/sidecar, tag validation, configured proxy | unsafe tag tested; live API and proxy fixture pending |
| Download | `downloader.py` | 1/4/16 Range, resume, SHA-256, cancellation, idle timeout | >30s, stall, small asset, ignored Range tests passed; ETag mutation pending |
| Proxy | `network.py` | direct/system/custom | unit tests; real Windows switching pending |
| State | `storage.py` | Windows process lock, merge, atomic replace, corrupt JSON isolation | two process writes, killed owner, timeout, corrupt JSON tests passed |
| Installation | `windows.py`, `workflow.py` | independent non-elevated worker | harmless EXE marker after parent exit; crash windows pending |
