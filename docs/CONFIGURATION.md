# GoUpdateCore 1.1.0 configuration

Both UTF-8 JSON objects require schema_version 3. Each is limited to 1 MiB. Unknown fields, invalid types and out-of-range settings fail validation. Use init in a fresh data root, copy reviewed values and run validate. init never overwrites files. There is no v2 importer. The download state and resume formats have independent versions.

## data/userdata.json

| Section | Keys and defaults |
| --- | --- |
| defaults | url or manifest_url (mutually exclusive), destination (download directory), filename, asset_pattern (one GitHub asset glob), target_version (Release tag or manual fallback), expected_sha256 (64 hexadecimal characters). Strings default to empty. |
| defaults.threads | Optional integer from 1 to download.max_threads. Omit to inherit the core default. |
| version | current_version, latest_version, location (empty strings), source (manual), json_key (version). |

Explicit task fields override user settings. Changing url, target_version, asset_pattern or manifest_url clears the inherited digest. Supply the digest again for the new resource. CLI uses hyphens for underscores. The version group maps to current_version, latest_version, version_source, version_location and version_json_key on the wire.

## data/coredata.json

| Section | Keys and defaults |
| --- | --- |
| update | auto_check true starts one check after IPC ready. auto_download false. If enabled, a manual or startup check with update_available and one resolved resource can download. A busy or duplicate automatic task is skipped. Both switches may be false. |
| download | max_threads 32 (1–64), default_threads 4 (1 through max, default reduced if max is lower), retry_count 3 (0–10 extra attempts), max_file_size_mb 2048 (1–1048576 MiB). One active transfer per root. |
| security | require_https true, require_sha256 false, auto_sha256 false (probe direct URL plus .sha256), verify_etag true, signature_required false (manifest only), allow_private_hosts false, allowed_hosts [] (exact host names, include redirect hosts), trusted_manifest_keys {} (key ID to Base64 Ed25519 public key of 32 bytes). |
| network | proxy_mode system, proxy_url empty, user_agent empty (GoUpdateCore/1.1.0). connect_seconds 10, header_seconds 15, metadata_seconds 30, stall_seconds 15. Each integer 1–600. |
| host | heartbeat_seconds 0 (disabled, 0–3600), write_seconds 5 (1–120). IPC only. |
| logging | enabled true, level INFO, file true, console false, max_mb 10 (1–1024), max_files 5 (1–100), max_total_mb 100 (1–10240), clear_on_success true, clear_on_failure false. See [CSV specification](LOGGING_SPEC.md). |
| cleanup | clear_state_on_success true, clear_temp_on_success true. Cancelled and failed transfers retain recovery data. |

## Version and notes

manual uses latest_version or target_version. json and txt accept an explicit local path or a URL. Relative paths start at the data root. The UTF-8 file is limited to 64 KiB. A BOM is accepted. JSON keys may be dotted. github_release uses a GitHub Release page or API URL in location or url. The tag supplies the version. Ambiguous assets prevent automatic download.

Trim whitespace and one optional v/V. Compare up to 64 decimal components left to right, treating absent components as zero. Leading zeroes are insignificant. Input is capped at 256 bytes. Alpha, Beta and RC are case insensitive and precede stable releases in that order. An optional numeric suffix sorts numerically. A valid +build suffix is ignored. Unknown labels yield unknown. Results are ahead, up_to_date, update_available, unknown or check_failed.

GitHub metadata is capped at 2 MiB. Notes come from the same response, may be absent and are truncated to a valid UTF-8 prefix of at most 64 KiB. GitHub Markdown is unsigned. A manifest may contain top-level release_notes as plain text. Only signed and successfully verified content may have notes_verified true. Treat all text as untrusted, including verified notes.

## Network and verification

Direct mode skips proxies. Custom accepts HTTP, HTTPS or SOCKS5 proxy_url. System uses scheme-specific environment variables, then ALL_PROXY, then another configured HTTP(S) variable. Uppercase takes priority within each pair. Windows falls back to the current user's Internet Settings registry values. PAC execution is unsupported. Linux and macOS use environment variables only. This resolver does not use NO_PROXY. An explicit proxy is a trusted network boundary and may resolve remote DNS itself. Use direct mode for local destination-IP enforcement.

Every redirect is checked. GitHub API redirects are refused. Metadata requests have an overall deadline. Downloads use connection, TLS, header and socket idle limits. Retryable failures use cancellable exponential backoff capped at 60 seconds, including bounded Retry-After and quota reset hints. An ordinary 403 is permanent.

Explicit direct hashes take precedence. With auto_sha256, a missing direct sidecar (404) is allowed only when hashes are optional. Other sidecar errors fail. GitHub uses an exact matching sidecar or a unique fallback from the same Release. Conflicting hashes fail. Manifest schema 1 uses version and installer fields name, url, size and sha256. The signature object carries algorithm ed25519, key_id and Base64 value. Sign compact sorted UTF-8 JSON excluding signature. A present invalid signature always fails. A computed hash alone does not authenticate the source.


The global logging.max_total_mb budget is best effort. Live sessions may temporarily exceed it. See [retention and recovery](LOGGING_SPEC.md). Automatic direct sidecar lookup starts at the resource URL plus .sha256. CDN redirects must pass the same per-hop host and transport checks.
