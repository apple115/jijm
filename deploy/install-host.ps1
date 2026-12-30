#Requires -Version 5.1
<#
.SYNOPSIS
    Installs jijm-host (Windows + WSL dual-environment host + GPU screencast sidecar).
.DESCRIPTION
    Downloads the verified jijm-host-windows-amd64.zip bundle into %LOCALAPPDATA%\jijm\bin,
    adds it to the user PATH, registers the interactive Task Scheduler logon task
    (RunLevel=Highest so remote control works across elevated apps), and starts the host.
#>
[CmdletBinding()]
param(
    [string]$ReleaseBase = $(if ($env:JIJM_HOST_RELEASE_BASE) { $env:JIJM_HOST_RELEASE_BASE } else { "https://github.com/apple115/jijm-releases/releases/download/host-latest" }),
    [string]$InstallDir = $(Join-Path $env:LOCALAPPDATA "jijm\bin"),
    [switch]$RelayOnly,
    [switch]$NoTray,
    [switch]$SkipService
)

$ErrorActionPreference = "Stop"
$ProgressPreference = "SilentlyContinue"

$ReleaseBase = $ReleaseBase.TrimEnd("/")
$ManifestUrl = "$ReleaseBase/jijm-host-manifest.json"
Write-Host "Fetching jijm-host manifest from $ManifestUrl ..."
$Manifest = Invoke-RestMethod -Uri $ManifestUrl -UseBasicParsing

$Asset = $Manifest.architectures."windows-amd64"
if (-not $Asset) {
    throw "Manifest at $ManifestUrl does not contain a windows-amd64 build."
}

$AssetUrl = if ($Asset.url) { $Asset.url } else { "$ReleaseBase/$($Asset.name)" }
$TempDir = Join-Path ([System.IO.Path]::GetTempPath()) ("jijm-host-install-" + [Guid]::NewGuid().ToString("N"))
New-Item -ItemType Directory -Path $TempDir -Force | Out-Null

try {
    $ZipPath = Join-Path $TempDir $Asset.name
    Write-Host "Downloading $($Asset.name) (version $($Manifest.version)) ..."
    Invoke-WebRequest -Uri $AssetUrl -OutFile $ZipPath -UseBasicParsing

    $ActualHash = (Get-FileHash -Path $ZipPath -Algorithm SHA256).Hash.ToLowerInvariant()
    if ($ActualHash -ne $Asset.sha256.ToLowerInvariant()) {
        throw "SHA-256 mismatch for $($Asset.name): expected $($Asset.sha256), got $ActualHash"
    }

    $ExtractDir = Join-Path $TempDir "extract"
    Expand-Archive -Path $ZipPath -DestinationPath $ExtractDir -Force

    New-Item -ItemType Directory -Path $InstallDir -Force | Out-Null
    $HostExe = Join-Path $InstallDir "jijm-host.exe"
    $WincastExe = Join-Path $InstallDir "jijm-wincast.exe"

    # Stop existing task before replacing binaries.
    & schtasks /End /TN "jijm-host" 2>$null | Out-Null

    foreach ($BinName in @("jijm-host.exe", "jijm-wincast.exe")) {
        $Src = Get-ChildItem -Path $ExtractDir -Filter $BinName -Recurse | Select-Object -First 1
        if (-not $Src) {
            if ($BinName -eq "jijm-host.exe") {
                throw "Release archive did not contain jijm-host.exe"
            }
            continue
        }
        $Dst = Join-Path $InstallDir $BinName
        $Backup = "$Dst.old"
        if (Test-Path $Backup) { Remove-Item -Force $Backup -ErrorAction SilentlyContinue }
        if (Test-Path $Dst) { Move-Item -Force $Dst $Backup }
        Copy-Item -Force $Src.FullName $Dst
    }

    # Add InstallDir to User PATH idempotently.
    $UserPath = [Environment]::GetEnvironmentVariable("Path", "User")
    $Entries = @($UserPath -split ";" | Where-Object { $_ -ne "" })
    if (-not ($Entries | Where-Object { $_.TrimEnd("\") -ieq $InstallDir.TrimEnd("\") })) {
        $NewPath = if ($UserPath) { "$UserPath;$InstallDir" } else { $InstallDir }
        [Environment]::SetEnvironmentVariable("Path", $NewPath, "User")
        $env:Path = "$env:Path;$InstallDir"
        Write-Host "Added $InstallDir to user PATH."
    }

    Write-Host "Installed jijm-host $($Manifest.version) to $InstallDir"

    if (-not $SkipService) {
        $ServiceArgs = @("service", "install", "--bin", $HostExe)
        if ($RelayOnly) { $ServiceArgs += "--relay-only" }
        if ($NoTray) { $ServiceArgs += "--no-tray" }
        & $HostExe @ServiceArgs
        if ($LASTEXITCODE -ne 0) {
            Write-Warning "Task Scheduler installation requires an elevated PowerShell. Re-run: jijm-host service install"
        } else {
            & $HostExe service start
        }
    }

    Write-Host ""
    Write-Host "Next steps:"
    Write-Host "  1. Run 'jijm-host doctor' to verify WSL distros, embedded Linux executor, and GPU encoder."
    Write-Host "  2. Run 'jijm-host pair' to pair your iPhone / iPad."
}
finally {
    Remove-Item -Recurse -Force $TempDir -ErrorAction SilentlyContinue
}
