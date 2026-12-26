param([string]$ProjectRoot = (Split-Path -Parent $PSScriptRoot),[string]$OutDir='dist')
$ErrorActionPreference='Stop'
& (Join-Path $ProjectRoot 'scripts/build.ps1') -TargetOS windows -Arch amd64 -OutDir $OutDir
