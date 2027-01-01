# Building GoUpdateCore 1.2.1

Use the Go 1.27 toolchain on the build host. The verified toolchain was Go 1.27.4 on Windows amd64. The build uses the Go standard library and one pinned Go project dependency, golang.org/x/sys v0.46.0. Unix no-overwrite rename and Windows reparse-point-safe file opening use its syscall bindings. The module uses a BSD 3-Clause license. Keep its [license notice](DEPENDENCIES.md) when redistributing a binary containing it. A Python runtime, packer and C toolchain are unnecessary. Run the scripts from a trusted checkout with the host GOOS and GOARCH left at their defaults. Use a fresh output directory for each release.

## PowerShell

~~~powershell
.\scripts\build.ps1
.\scripts\build.ps1 -TargetOS linux -Arch arm64 -OutDir dist-one
.\scripts\build_windows.ps1 -OutDir dist-windows
~~~

The first command builds all six targets. The last is the Windows amd64 shortcut. If local script execution is restricted, use the direct Go invocation below. No persistent execution policy change is needed.

## POSIX shell

~~~sh
sh scripts/build.sh
sh scripts/build.sh -os darwin -arch amd64 -out dist-one
~~~

Both entry points use the same Go standard-library driver. Relative output paths start at the project root. Use both target flags or neither. Operating systems are windows, linux and darwin. Architectures are amd64 and arm64.

~~~sh
go run -buildvcs=false ./scripts/build.go -os windows -arch arm64 -out dist-one
~~~

The driver sets CGO_ENABLED=0, GOOS and GOARCH per child and passes -buildvcs=false, -trimpath and -ldflags="-s -w". It reads binary metadata before packaging and verifies that main.go declares `const version = "1.2.1"`. Build errors return a nonzero status. Discard incomplete output after failure. Single-target runs include existing recognized 1.2.1 files in checksum lists, so avoid mixing builds from different revisions.

## Output and verification

Each base name follows GoUpdateCore-v1.2.1-<os>-<arch>. Raw programs are in dist/binaries. Windows programs use .exe. The dist/release directory holds Windows ZIPs and Unix tar.gz archives, each with an adjacent .sha256 file. Each archive contains GoUpdateCore.exe or GoUpdateCore, the root Zlib LICENSE and the x/sys license as x-sys-LICENSE.txt. Unix executable mode is 0755. Both directories have independent SHA256SUMS.txt files. Check from the corresponding directory.

~~~powershell
Set-Location dist/release
Get-Content SHA256SUMS.txt | ForEach-Object {
    $digest, $file = $_ -split '  ', 2
    if ((Get-FileHash -LiteralPath $file -Algorithm SHA256).Hash -ne $digest) { throw $file }
}
~~~

~~~sh
cd dist/release
sha256sum -c SHA256SUMS.txt    # Linux
shasum -a 256 -c SHA256SUMS.txt # macOS
~~~

A checksum requires a trusted reference. Archives are unsigned. Review native verification status in [Platforms](PLATFORMS.md) before distribution.

## Testing

Run `go vet ./...`, `go test ./... -count=1` and `go test -race ./... -count=1` on a native host. Race testing additionally requires a supported native race toolchain. Keep validation/python_manifest_* fixtures in the checkout. Compiling a test binary for another GOOS/GOARCH checks platform-specific references; it does not exercise runtime behavior.
