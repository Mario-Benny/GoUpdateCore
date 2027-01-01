# GoUpdateCore 1.2.1 configuration

Both UTF-8 JSON objects require schema_version 5. Each is limited to 1 MiB. Unknown fields, invalid types and out-of-range settings fail validation. Run `init` beside the core executable, copy reviewed values and run `validate`. `init` never overwrites files. Earlier configuration schemas require a fresh initialization. The download state and resume formats have independent versions.

## Fixed runtime root

The runtime root is always the directory containing the running core executable (resolved via `os.Executable()`), independent of the caller's working directory. There is no `--data-root` option and no AppData fallback. Startup rejects an unwritable root or a symbolic link or reparse point in a runtime directory with `FileError`. `init` creates `data/`, `download/`, `download/temp/` and the two config files.

## data/userdata.json

| Section | Keys and defaults |
| --- | --- |
| defaults | url or manifest_url (mutually exclusive), filename, asset_pattern (one GitHub asset glob), target_version (Release tag or manual fallback), expected_sha256 (64 hexadecimal characters). Strings default to empty. |
| trusted_manifest_keys | Object mapping key IDs to Base64 Ed25519 public keys of 32 bytes. Default is an empty object. |
| defaults.threads | Optional integer from 1 to download.max_threads. Omit to inherit the core default. |
| version | current_version, latest_version, location (empty strings), source (manual), json_key (version). |

Explicit task fields override user settings. Changing url, target_version, asset_pattern or manifest_url clears the inherited digest. Supply the digest again for the new resource. CLI uses hyphens for underscores. The version group maps to current_version, latest_version, version_source, version_location and version_json_key on the wire.

## data/coredata.json

| Section | Keys and defaults |
| --- | --- |
| update | auto_check true starts one check after IPC ready. auto_download false. If enabled, a manual or startup check with update_available and one resolved resource can download. A busy or duplicate automatic task is skipped. Both switches may be false. |
| download | max_threads 32 (1–64), default_threads 4 (1 through max, default reduced if max is lower), retry_count 3 (0–10 extra attempts), max_file_size_mb 2048 (1–1048576 MiB). One active transfer per root. |
| security | require_https true, require_sha256 false, auto_sha256 false (probe direct URL plus .sha256), verify_etag true, signature_required false (manifest only), allow_private_hosts false, allowed_hosts [] (exact host names, include redirect hosts). |
| network | proxy_mode system, proxy_url empty, user_agent empty (GoUpdateCore/1.2.1). connect_seconds 10, header_seconds 15, metadata_seconds 30, stall_seconds 15. Each integer 1–600. |
| host | heartbeat_seconds 0 (disabled, 0–3600), write_seconds 5 (1–120). IPC only. |
| logging | enabled true, delete_on_success true, remove_info_on_failure true, record_heartbeat true, console_output false. See [text LOG specification](LOGGING_SPEC.md). |
| cleanup | clear_state_on_success true, clear_temp_on_success true. Cancelled and failed transfers retain recovery data. When clear_temp_on_success is true, a new download also sweeps task caches reliably proven already delivered after an interrupted post-publish cleanup. |

## Configuration errors

Configuration loading classifies failures with stable IPC error codes in the `config` category (`retryable=false`). `loadConfig` returns the same typed error to the CLI, `validate`, and the IPC server, so classification does not depend on message text:

| Code | Meaning |
| --- | --- |
| ConfigNotInitialized | The runtime `data/` directory does not exist; run `init` beside the executable. |
| ConfigMissing | `data/` exists but `userdata.json` or `coredata.json` is absent; run `init` to create missing files without overwriting existing ones. |
| ConfigReadFailed | A configuration path is unsafe (symlink, reparse point, directory or non-regular file) or unreadable. |
| ConfigInvalidJSON | A configuration file is not a UTF-8 JSON object (including files above 1 MiB). |
| ConfigSchemaMismatch | `schema_version` is missing or differs from 5. |
| ConfigInvalid | A known field has an invalid type or out-of-range value, an unknown field is present, or a resolved setting (URL policy, digest, trusted key, proxy) is invalid. |

In CLI mode configuration failures exit with code 2 and write the structured error object to stderr. In IPC mode a startup configuration failure emits `ready` with `ready=false` and a structured `error` object (including `code` and `category`), writes LOG events `CONFIG_INVALID` and `CORE_START_FAILED`, and exits with code 2. A configuration change made after startup is reported as a per-request error response for `check` or `download`; a healthy session stays alive. `ValueError` remains reserved for IPC frames, request fields, task parameters, and explicit task input.

## When configuration changes take effect

Each CLI invocation reads the configuration files when it starts. The IPC server also reloads both files for every accepted `check` or `download` request, so download parameters, host policy, digest requirements and logging choices for the next task take effect without a `reload` command. There is no hot-reload protocol:

- A task already running when a file changes keeps using the configuration snapshot with which it started.
- Session-level settings such as `host.heartbeat_seconds` and `host.write_seconds` are fixed when the IPC session starts and require restarting the IPC process to change.
- `update.auto_check` controls startup behavior and takes effect on the next startup; `update.auto_download` is evaluated for each completed check that resolves a resource.
- A single runtime root allows only one active download task. Concurrent requests, including `clean`, receive the normal `Busy` feedback instead of starting parallel work.

## Version and notes

manual uses latest_version or target_version. json and txt accept an explicit local path or a URL. Relative paths start at the runtime root. The UTF-8 file is limited to 64 KiB, must be a regular non-symlink file, and a BOM is accepted. JSON keys may be dotted. github_release uses a GitHub Release page or API URL in location or url. The tag supplies the version. Ambiguous assets prevent automatic download.

Trim whitespace and one optional v/V. Compare up to 64 decimal components left to right, treating absent components as zero. Leading zeroes are insignificant. Input is capped at 256 bytes. Alpha, Beta and RC are case insensitive and precede stable releases in that order. An optional numeric suffix sorts numerically. A valid +build suffix is ignored. Unknown labels yield unknown. Results are ahead, up_to_date, update_available, unknown or check_failed.

GitHub metadata is capped at 2 MiB. Notes come from the same response, may be absent and are truncated to a valid UTF-8 prefix of at most 64 KiB. GitHub Markdown is unsigned. A manifest may contain top-level release_notes as plain text. Only signed and successfully verified content may have notes_verified true. Treat all text as untrusted, including verified notes.

## Network, proxy and verification

Direct mode skips proxies. Custom accepts HTTP, HTTPS or SOCKS5 proxy_url. System uses scheme-specific environment variables, then ALL_PROXY, then another configured HTTP(S) variable; uppercase takes priority within each pair. Windows falls back to the current user's Internet Settings registry values. PAC execution is unsupported. Linux and macOS use environment variables only. `NO_PROXY` / `no_proxy` and Windows `ProxyOverride` bypass rules are honored across all modes. An explicit proxy is a trusted network boundary and may resolve remote DNS itself. Use direct mode for local destination-IP enforcement. Proxy endpoints are not filtered as destinations, so local proxies such as 127.0.0.1 remain usable when private destinations are disabled.

When allow_private_hosts is false, URL literal hosts and resolved direct-connection addresses share one blocked-address policy: private, loopback, link-local, unspecified, multicast, plus shared address space 100.64.0.0/10, benchmarking 198.18.0.0/15 and IETF protocol assignments 192.0.0.0/24. The globally reachable anycast addresses 192.0.0.9 and 192.0.0.10 are allowed. Enabling allow_private_hosts bypasses this policy for trusted private environments.

Every redirect is checked, including GitHub Release sidecar hosts. GitHub API redirects are refused. Metadata requests have an overall deadline. Downloads use connection, TLS, header and socket idle limits. Retryable failures use cancellable exponential backoff capped at 60 seconds, including bounded Retry-After and quota reset hints. An ordinary 403 is permanent.

Explicit direct hashes take precedence. With auto_sha256, a missing direct sidecar (404) is allowed only when hashes are optional. Other sidecar errors fail. GitHub uses an exact matching sidecar or a unique fallback from the same Release. Conflicting hashes fail. Manifest schema 1 uses version and installer fields name, url, size and sha256. The signature object carries algorithm ed25519, key_id and Base64 value. Sign compact sorted UTF-8 JSON excluding signature. A present invalid signature always fails. A computed hash alone does not authenticate the source.

## Publication

Range parts and merged files live under `download/temp/`. The completed file is checked there, then moved atomically into `download/` with the no-overwrite primitive for the platform. An existing filename returns `FileError`. SHA-256 comparison is `skipped` if there is no expected digest, and manifest signature verification is `skipped` for unsigned sources when allowed. A present signature is always checked. A calculated SHA-256 alone provides no authentication. See [runtime files](RUNTIME_FILE_INVENTORY.md).
