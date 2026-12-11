# Configuration (schema 2)

## 1.0.0 version and update settings

Existing schema-2 files remain readable. New `init` templates add a `version` object to `userdata.json` and an `update` object to `coredata.json`; neither file is overwritten by `init`. For existing data roots, add these objects manually when needed:

```json
"version": {"current_version":"1.2.0","latest_version":"1.3.0","source":"manual","location":"","json_key":"version"}
```

`source` is `manual`, `json`, `txt`, or `github_release`. JSON/TXT `location` may be an absolute file path, a path relative to `--data-root`, or an HTTP(S) URL subject to the same allowlist, proxy, redirect and timeout policy as other metadata. JSON `json_key` supports dotted nested keys such as `application.latest_version`. TXT accepts a UTF-8 BOM and surrounding whitespace. Local and remote version responses are capped at 64 KiB. For `github_release`, `location` is a GitHub Release page/latest/API URL; the Release tag supplies the latest version. When it also supplies a unique download asset, one metadata result is reused. An ambiguous asset still allows a version result with a reason, but cannot trigger automatic download. Existing `defaults.current_version` and `defaults.target_version` remain readable; `version.current_version` takes precedence over the old default, while explicit CLI/IPC values take highest precedence. Invalid or incomplete versions yield `unknown`, and file/network/JSON failures yield `check_failed`.

```json
"update": {"auto_check":true,"auto_download":false}
```

`auto_check` runs once, asynchronously, after the IPC service emits its `ready` event. It does not run for CLI `init`, `validate`, `version`, `clean`, or help. `auto_download` applies to an automatic or manual check that confirms `update_available` and resolves one asset. Busy or duplicate downloads are skipped, never queued or counted as success. Both switches can be false for plain download-engine use. An explicit `download` remains version-independent. CLI/IPC overrides include `latest_version`, `version_source`, `version_location`, and `version_json_key` in addition to the existing fields. Overrides never write back to userdata.

For unknown-length HTTP(S) direct responses, 1.0.0 uses a capped single-connection stream and restarts from byte zero after interruption. The Range engine remains the path for resources with a known size. Without an expected digest, a formally completed chunked response cannot prove publisher intent; set `require_sha256=true` and provide a trusted expected digest when authenticity is required.

`GoUpdateCore.exe init --data-root <root>` creates `data/userdata.json` and `data/coredata.json` only if absent. It also creates `download/temp/`; it never overwrites an existing file. Run `validate` offline after editing. A blank default URL is allowed. `download` needs a URL or manifest URL; `check` can also operate with version information alone. Legacy schema-1 configuration is rejected with a migration error and is never silently rewritten.

## User defaults

`userdata.json` holds parameters for a typical command:

```json
{
  "schema_version": 2,
  "defaults": {
    "url": "https://example.com/resource.zip",
    "destination": "",
    "filename": "",
    "asset_pattern": "",
    "threads": 4,
    "current_version": "",
    "target_version": "",
    "expected_sha256": "",
    "manifest_url": ""
  }
}
```

Priority is explicit CLI/IPC parameter, then matching `defaults` value, then built-in default. An empty destination uses `<root>/download`; a relative destination is based on the data root, not the process working directory. When a caller explicitly changes URL, target version, asset pattern or manifest URL without an explicit `expected_sha256`, the default hash is discarded so it cannot be applied to another resource. A changed destination or thread count does not change resource identity. An explicit hash must be 64 hexadecimal characters.

`--url`, `--destination`, `--filename`, `--asset-pattern`, `--threads`, `--current-version`, `--target-version`, `--expected-sha256` and `--manifest-url` map to the matching IPC parameter names with underscores. For a signed manifest, specify `manifest_url` and leave `url` empty; an explicit CLI/IPC URL supersedes a default manifest URL and vice versa.

## Core policy

`coredata.json` holds policy, not the current resource's URL or expected hash. Important keys and defaults:

| Section/key | Default | Meaning |
| --- | --- | --- |
| `download.default_threads` | `4` | Used when userdata and request omit threads |
| `download.max_threads` | `32` | Configurable cap 1–64 for one file |
| `download.allowed_threads` | legacy | Old array maximum is migration cap unless max_threads is set; listed values no longer restrict selection |
| `download.max_concurrent_tasks` | legacy `1` only | New templates omit it. One active download per data root is fixed by design; old `1` remains readable and other values are rejected. |
| `download.retry_count` | `3` | Retries after the initial transfer attempt, range 0–10 |
| `download.max_file_size_mb` | `2048` | Maximum accepted advertised resource size |
| `download.strict_file_type` | `true` | Apply extension allowlist |
| `download.allowed_extensions` | exe, msi, msix, msixbundle, app, dmg, pkg, apk, deb, rpm, appimage, zip, 7z, tar.gz | Case-insensitive suffixes, including multi-part suffixes |
| `security.require_https` | `true` | Reject HTTP when true; other schemes are always rejected |
| `security.require_sha256` | `false` | Require a trusted expected digest when true |
| `security.verify_etag` | `true` | ETag-based resume identity; when false, unproven old parts restart from zero |
| `security.signature_required` | `false` | Require valid Ed25519 signature for a manifest |
| `security.allowed_hosts` | `[]` | Exact hostname allowlist; an empty list does not authorize network access |
| `security.allow_private_hosts` | `false` | Explicitly permit private/loopback IP URLs for controlled local sources |
| `security.trusted_manifest_keys` | `{}` | External Ed25519 public keys, base64 encoded |
| `network.proxy_mode` | `system` | `direct`, `system`, or `custom` |
| `network.proxy_url` | empty | Required for custom mode |
| `cleanup.clear_state_on_success` | `true` | Remove completed `download/state.json` after result is retained for the caller |
| `cleanup.clear_logs_on_success` | `true` | Remove this task's log after success |
| `cleanup.clear_temp_on_success` | `true` | Remove this task's parts and resume metadata after success |

If `require_sha256=false`, a supplied expected digest is still enforced. Every completed resource has its length checked and its actual SHA-256 calculated. Extension filtering is a file selection rule, not proof that the content is safe. Disabling ETag verification never permits blind mixing of old parts. `signature_required` affects only manifest sources; unsigned direct URLs remain direct URLs, and a present but invalid manifest signature is rejected even if signatures are optional.

Metadata clients have a 30-second whole-request timeout. Connection and TLS handshake limits are 10 seconds each, response-header timeout is 15 seconds, and download idle-read stall is 15 seconds. Large downloads have no whole-transfer deadline; they remain cancellable. Proxy credentials are never printed to IPC stdout. PAC is not executed.

The default file type list can be edited; `strict_file_type=false` accepts other single-file formats while still rejecting dangerous names, path traversal, symlinked cache directories, size mismatch and output conflicts. The host allowlist and every redirect hop are checked independently. For local HTTP testing, explicitly set `require_https=false`, `allow_private_hosts=true` and allowlist the local hostname. Do not use that policy for public production downloads.

## Legacy configuration migration

Create schema-2 configuration in a new data root or save a separate copy of schema-1 files before editing. `init` will not overwrite existing legacy files, and `validate` will report the unsupported schema. Remove the old `installer`, `restart`, `application`, `update_source` and `interface` sections from user configuration; move relevant URL, version, asset pattern and hash values into `defaults`. Keep network and trust policy in `coredata.json`. The old signed-manifest JSON wire format still uses `installer` as the asset field, solely for signature compatibility.


For one file, connection count resolves in this order: explicit CLI/IPC threads, userdata.defaults.threads, coredata.download.default_threads (4). All are integers from 1 through max_threads; the implementation hard cap is 64. --threads 8, 12, 16, 24 and 32 are ordinary values. Small files and servers without Range support can reduce actual_threads, with downgrade_reason in the result. Changing the connection count invalidates incompatible resume part boundaries and reports resume_reset_reason. Connection count does not change the one-active-download-task limit per data root.
