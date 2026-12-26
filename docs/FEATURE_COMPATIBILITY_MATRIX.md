# Interface changes in GoUpdateCore 1.1.0

| Area | Current interface | Integration action |
| --- | --- | --- |
| IPC | [JSON Lines v3](IPC_PROTOCOL.md) | Require ready, route by type and seq, handle host loss and error objects. |
| Configuration | [Schema 3](CONFIGURATION.md) | Initialize a fresh root and review policy. No legacy migration or file extension filters. |
| Download | 1–64 target HTTP connections, ETag recovery, entire-file SHA-256, single active task per root | Read actual_threads and downgrade_reason. |
| Versions | Decimal segments, Alpha, Beta, RC, optional build metadata | Handle unknown and check_failed separately. |
| Signature | Manifest schema 1, Python-compatible canonical test fixture, Ed25519 | Provide trusted keys externally. |
| Diagnostics | [CSV schema 1](LOGGING_SPEC.md) | Consume structured events and nullable fields. |
| Lifecycle | Host owns installation and execution | There is no install command or worker. |
| Platforms | Windows validation, Linux/macOS source paths | Native non-Windows validation pending. |

