param(
 [ValidateSet('all','windows','linux','darwin')][string]$TargetOS='all',
 [ValidateSet('all','amd64','arm64')][string]$Arch='all',
 [string]$OutDir='dist'
)
$ErrorActionPreference='Stop'
Push-Location -LiteralPath (Split-Path -Parent $PSScriptRoot)
try {
    go run -buildvcs=false ./scripts/build.go -os $TargetOS -arch $Arch -out $OutDir
    if ($LASTEXITCODE -ne 0) { throw "Build failed ($LASTEXITCODE)" }
} finally { Pop-Location }
