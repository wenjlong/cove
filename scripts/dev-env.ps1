<#
.SYNOPSIS
  One-click local debug environment for Cove on Windows (Relay + Desktop or Headless serve).

.DESCRIPTION
  Builds Cove binaries from the current working tree with CGO_ENABLED=0 (unless
  -NoBuild is specified), sets up an isolated local profile via COVE_PREFS_PATH
  under dist\dev-env\profile (so real Cove settings, threads, and paired devices
  are never touched), persists a shared relay secret in profile\relay-secret, and
  starts the selected processes in titled console windows for easy debugging.

  Compatible with both Windows PowerShell 5.1 and PowerShell 7+ (pwsh).

.EXAMPLE
  .\scripts\dev-env.ps1
  # Builds from source and starts Relay (0.0.0.0:8421) + Desktop Cove (connected to Relay).

.EXAMPLE
  .\scripts\dev-env.ps1 -Mode relay
  # Builds cove-serve.exe and starts only the Relay server (0.0.0.0:8421).

.EXAMPLE
  .\scripts\dev-env.ps1 -Mode headless -Repo D:\projects\my-app
  # Builds cove-serve.exe and starts Relay (0.0.0.0:8421) + headless cove-serve (0.0.0.0:8420).

.EXAMPLE
  .\scripts\dev-env.ps1 -NoBuild
  # Reuses previously built binaries in dist\dev-env\bin.

.EXAMPLE
  .\scripts\dev-env.ps1 -Status
  .\scripts\dev-env.ps1 -Stop
#>
[CmdletBinding()]
param(
    [ValidateSet("all", "relay", "headless", "desktop")]
    [string]$Mode = "all",
    [string]$RelayAddr = "0.0.0.0:8421",
    [string]$ServeAddr = "0.0.0.0:8420",
    [string]$RelaySecret = "",
    [string]$DataDir = "",
    [string[]]$Repo = @(),
    [switch]$NoBuild,
    [switch]$Stop,
    [switch]$Status,
    [switch]$ResetProfile,
    [switch]$Force
)

Set-StrictMode -Version Latest
$ErrorActionPreference = "Stop"

$ScriptDir = $PSScriptRoot
$RepoRoot = (Resolve-Path (Join-Path $ScriptDir "..")).Path

if ([string]::IsNullOrWhiteSpace($DataDir)) {
    $DataDir = Join-Path $RepoRoot "dist\dev-env"
} elseif (-not [System.IO.Path]::IsPathRooted($DataDir)) {
    $DataDir = Join-Path $RepoRoot $DataDir
}

$BinDir = Join-Path $DataDir "bin"
$ProfileDir = Join-Path $DataDir "profile"
$PrefsPath = Join-Path $ProfileDir "preferences.json"
$SecretPath = Join-Path $ProfileDir "relay-secret"
$PidsPath = Join-Path $DataDir "pids.json"
$CoveExe = Join-Path $BinDir "cove.exe"
$CoveServeExe = Join-Path $BinDir "cove-serve.exe"
$DefaultRelayHostID = "host-local-dev"
$Utf8NoBom = New-Object System.Text.UTF8Encoding($false)

function Write-Utf8NoBom {
    param(
        [Parameter(Mandatory = $true)][string]$Path,
        [Parameter(Mandatory = $true)][string]$Content
    )
    $parent = Split-Path -Parent $Path
    if ($parent -and -not (Test-Path -LiteralPath $parent)) {
        New-Item -ItemType Directory -Path $parent -Force | Out-Null
    }
    [System.IO.File]::WriteAllText($Path, $Content, $Utf8NoBom)
}

function Write-Info {
    param([string]$Message)
    Write-Host "[dev-env] $Message" -ForegroundColor Cyan
}

function Write-Ok {
    param([string]$Message)
    Write-Host "[dev-env] $Message" -ForegroundColor Green
}

function Write-Warn {
    param([string]$Message)
    Write-Host "[dev-env] $Message" -ForegroundColor Yellow
}

function Split-HostPort {
    param([Parameter(Mandatory = $true)][string]$Addr)
    $trimmed = $Addr.Trim()
    if ($trimmed -match '^\[([^\]]+)\]:(\d+)$') {
        return [pscustomobject]@{ Host = $Matches[1]; Port = [int]$Matches[2] }
    }
    if ($trimmed -match '^([^:]*):(\d+)$') {
        return [pscustomobject]@{ Host = $Matches[1]; Port = [int]$Matches[2] }
    }
    throw "Invalid address '$Addr'. Expected host:port (for example 0.0.0.0:8421)."
}

function Get-ClientBaseUrl {
    param([Parameter(Mandatory = $true)][string]$ListenAddr)
    $hp = Split-HostPort -Addr $ListenAddr
    $h = $hp.Host.Trim()
    if ([string]::IsNullOrWhiteSpace($h) -or $h -in @("0.0.0.0", "*", "::")) {
        $h = "127.0.0.1"
    } elseif ($h.Contains(":") -and -not $h.StartsWith("[")) {
        $h = "[$h]"
    }
    return "http://${h}:$($hp.Port)"
}

function Get-ShellExe {
    $current = Get-Command "powershell.exe" -ErrorAction SilentlyContinue
    if ($current) {
        return $current.Source
    }
    $pwsh = Get-Command "pwsh" -ErrorAction SilentlyContinue
    if ($pwsh) {
        return $pwsh.Source
    }
    throw "Could not locate powershell.exe or pwsh."
}

function Test-RelayHealth {
    param([Parameter(Mandatory = $true)][string]$BaseUrl)
    try {
        $resp = Invoke-RestMethod -Uri "$BaseUrl/health" -Method Get -TimeoutSec 2 -ErrorAction Stop
        if ($resp -and $resp.PSObject.Properties["role"] -and $resp.role -eq "relay") {
            return $resp
        }
        return $null
    } catch {
        return $null
    }
}

function Get-PortOwners {
    param([Parameter(Mandatory = $true)][int]$Port)
    try {
        $conns = Get-NetTCPConnection -LocalPort $Port -State Listen -ErrorAction SilentlyContinue
        if (-not $conns) {
            return @()
        }
        $procIds = @($conns | Select-Object -ExpandProperty OwningProcess -Unique)
        $owners = @()
        foreach ($procId in $procIds) {
            $p = Get-Process -Id $procId -ErrorAction SilentlyContinue
            if ($p) {
                $owners += "$($p.ProcessName) (PID $procId)"
            } else {
                $owners += "PID $procId"
            }
        }
        return $owners
    } catch {
        return @()
    }
}

function New-RelaySecret {
    $bytes = New-Object byte[] 16
    $rng = New-Object System.Security.Cryptography.RNGCryptoServiceProvider
    try {
        $rng.GetBytes($bytes)
    } finally {
        $rng.Dispose()
    }
    $hex = ($bytes | ForEach-Object { $_.ToString("x2") }) -join ""
    return "cove_relay_$hex"
}

function Get-OrCreateRelaySecret {
    param([string]$Override)
    if (-not [string]::IsNullOrWhiteSpace($Override)) {
        $sec = $Override.Trim()
        Write-Utf8NoBom -Path $SecretPath -Content ($sec + "`n")
        return $sec
    }
    if (Test-Path -LiteralPath $SecretPath) {
        $existing = ([System.IO.File]::ReadAllText($SecretPath, $Utf8NoBom)).Trim()
        if (-not [string]::IsNullOrWhiteSpace($existing)) {
            return $existing
        }
    }
    $generated = New-RelaySecret
    Write-Utf8NoBom -Path $SecretPath -Content ($generated + "`n")
    Write-Info "Generated and saved relay secret: $SecretPath"
    return $generated
}

function Initialize-DevProfile {
    param([Parameter(Mandatory = $true)][string]$ClientRelayUrl)
    if (-not (Test-Path -LiteralPath $ProfileDir)) {
        New-Item -ItemType Directory -Path $ProfileDir -Force | Out-Null
    }
    if (-not (Test-Path -LiteralPath $PrefsPath)) {
        $prefs = [ordered]@{
            onboarded           = $true
            workspace_name      = "Cove Dev Workspace"
            hook_port           = "0"
            disable_auto_update = $true
            mobile_sync_enabled = $true
            relay_enabled       = $true
            relay_url           = $ClientRelayUrl
            relay_host_id       = $DefaultRelayHostID
        }
        $json = $prefs | ConvertTo-Json -Depth 4
        Write-Utf8NoBom -Path $PrefsPath -Content ($json + "`n")
        Write-Info "Created isolated dev profile: $PrefsPath"
        return
    }
    try {
        $existingJson = [System.IO.File]::ReadAllText($PrefsPath, $Utf8NoBom) | ConvertFrom-Json
        if ($existingJson.PSObject.Properties["relay_url"]) {
            $configured = [string]$existingJson.relay_url
            if (-not [string]::IsNullOrWhiteSpace($configured) -and $configured.TrimEnd("/") -ne $ClientRelayUrl.TrimEnd("/")) {
                Write-Warn "Existing profile relay_url is '$configured' (current Relay URL is '$ClientRelayUrl'). Use -ResetProfile or update Settings if needed."
            }
        }
    } catch {
        Write-Warn "Could not inspect existing ${PrefsPath}: $($_.Exception.Message)"
    }
}

function Invoke-WithEnv {
    param(
        [Parameter(Mandatory = $true)][hashtable]$Vars,
        [Parameter(Mandatory = $true)][scriptblock]$Script
    )
    $prev = @{}
    foreach ($k in $Vars.Keys) {
        $prev[$k] = [System.Environment]::GetEnvironmentVariable($k, "Process")
        [System.Environment]::SetEnvironmentVariable($k, $Vars[$k], "Process")
    }
    try {
        & $Script
    } finally {
        foreach ($k in $prev.Keys) {
            [System.Environment]::SetEnvironmentVariable($k, $prev[$k], "Process")
        }
    }
}

function Build-Binary {
    param(
        [Parameter(Mandatory = $true)][string]$Name,
        [Parameter(Mandatory = $true)][string]$Package,
        [Parameter(Mandatory = $true)][string]$OutPath
    )
    Write-Info "Building $Name ($Package) -> $OutPath"
    $sw = [System.Diagnostics.Stopwatch]::StartNew()
    Invoke-WithEnv -Vars @{ CGO_ENABLED = "0" } -Script {
        Push-Location $RepoRoot
        try {
            & go build -o $OutPath $Package
            if ($LASTEXITCODE -ne 0) {
                throw "go build failed for $Package (exit code $LASTEXITCODE)"
            }
        } finally {
            Pop-Location
        }
    }
    $sw.Stop()
    Write-Ok ("Built $Name in {0:N1}s" -f $sw.Elapsed.TotalSeconds)
}

function Read-TrackedPids {
    if (-not (Test-Path -LiteralPath $PidsPath)) {
        return @{}
    }
    try {
        $raw = [System.IO.File]::ReadAllText($PidsPath, $Utf8NoBom)
        $obj = $raw | ConvertFrom-Json
        $map = @{}
        foreach ($prop in $obj.PSObject.Properties) {
            $map[$prop.Name] = $prop.Value
        }
        return $map
    } catch {
        return @{}
    }
}

function Save-TrackedPids {
    param([Parameter(Mandatory = $true)][hashtable]$Map)
    $json = $Map | ConvertTo-Json -Depth 4
    Write-Utf8NoBom -Path $PidsPath -Content ($json + "`n")
}

function Get-ProcessesAtPath {
    param([Parameter(Mandatory = $true)][string]$ExePath)
    if (-not (Test-Path -LiteralPath $ExePath)) {
        return @()
    }
    $target = [System.IO.Path]::GetFullPath($ExePath)
    $baseName = [System.IO.Path]::GetFileNameWithoutExtension($target)
    $matches = @()
    foreach ($p in @(Get-Process -Name $baseName -ErrorAction SilentlyContinue)) {
        try {
            if ($p.Path -and [System.IO.Path]::GetFullPath($p.Path) -ieq $target) {
                $matches += $p
            }
        } catch {
            # Ignore inaccessible processes.
        }
    }
    return $matches
}

function Quote-PsLiteral {
    param([Parameter(Mandatory = $true)][string]$Value)
    return "'" + $Value.Replace("'", "''") + "'"
}

function Start-ComponentWindow {
    param(
        [Parameter(Mandatory = $true)][string]$Key,
        [Parameter(Mandatory = $true)][string]$Title,
        [Parameter(Mandatory = $true)][string]$ExePath,
        [string[]]$ExeArgs = @(),
        [string]$PrefsFile = "",
        [string]$RelaySecretFile = "",
        [string]$RelayUrl = ""
    )
    $runnerPath = Join-Path $DataDir "run-$Key.ps1"
    $argsLiteral = ""
    if (@($ExeArgs).Count -gt 0) {
        $argsLiteral = ($ExeArgs | ForEach-Object { Quote-PsLiteral -Value $_ }) -join ", "
    }

    $lines = @(
        "Set-StrictMode -Version Latest"
        "`$Host.UI.RawUI.WindowTitle = $(Quote-PsLiteral -Value $Title)"
        "Set-Location $(Quote-PsLiteral -Value $RepoRoot)"
    )
    if (-not [string]::IsNullOrWhiteSpace($PrefsFile)) {
        $lines += "`$env:COVE_PREFS_PATH = $(Quote-PsLiteral -Value $PrefsFile)"
    }
    if (-not [string]::IsNullOrWhiteSpace($RelayUrl)) {
        $lines += "`$env:COVE_RELAY_URL = $(Quote-PsLiteral -Value $RelayUrl)"
    }
    if (-not [string]::IsNullOrWhiteSpace($RelaySecretFile)) {
        $lines += "`$env:COVE_RELAY_SECRET = ([System.IO.File]::ReadAllText($(Quote-PsLiteral -Value $RelaySecretFile), (New-Object System.Text.UTF8Encoding(`$false)))).Trim()"
    }
    $lines += @(
        "`$exe = $(Quote-PsLiteral -Value $ExePath)"
        "`$exeArgs = @($argsLiteral)"
        "Write-Host ('[dev-env] Starting: ' + `$exe + ' ' + (`$exeArgs -join ' ')) -ForegroundColor Cyan"
        "& `$exe @exeArgs"
        "`$code = `$LASTEXITCODE"
        "if (`$code -ne 0) {"
        "    Write-Host ''"
        "    Write-Host ('[dev-env] Process exited with code ' + `$code) -ForegroundColor Red"
        "}"
    )

    Write-Utf8NoBom -Path $runnerPath -Content (($lines -join "`r`n") + "`r`n")
    $shellExe = Get-ShellExe
    $proc = Start-Process -FilePath $shellExe `
        -ArgumentList @("-NoProfile", "-ExecutionPolicy", "Bypass", "-NoExit", "-File", $runnerPath) `
        -PassThru

    return [pscustomobject]@{
        pid       = $proc.Id
        name      = $proc.ProcessName
        startTime = $proc.StartTime.ToUniversalTime().ToString("o")
        title     = $Title
    }
}

function Stop-TrackedWindow {
    param($Entry)
    if (-not $Entry) {
        return
    }
    try {
        $p = Get-Process -Id ([int]$Entry.pid) -ErrorAction SilentlyContinue
        if (-not $p) {
            return
        }
        $expectedName = [string]$Entry.name
        if ($expectedName -and $p.ProcessName -ne $expectedName) {
            return
        }
        if ($Entry.PSObject.Properties["startTime"] -and $Entry.startTime) {
            $actualStart = $p.StartTime.ToUniversalTime().ToString("o")
            if ($actualStart -ne [string]$Entry.startTime) {
                return
            }
        }
        Stop-Process -Id $p.Id -Force -ErrorAction SilentlyContinue
    } catch {
        # Ignore already exited process.
    }
}

function Show-DevStatus {
    param([Parameter(Mandatory = $true)][string]$ClientRelayUrl)
    Write-Host "=== Cove Local Dev Environment Status ===" -ForegroundColor White
    Write-Host "DataDir:    $DataDir"
    Write-Host "BinDir:     $BinDir"
    Write-Host "PrefsPath:  $PrefsPath"
    Write-Host "SecretPath: $SecretPath"
    Write-Host ""

    $health = Test-RelayHealth -BaseUrl $ClientRelayUrl
    if ($health) {
        Write-Ok "Relay ($ClientRelayUrl): UP (version=$($health.version), connected_hosts=$($health.connected_hosts))"
    } else {
        Write-Warn "Relay ($ClientRelayUrl): DOWN"
    }

    $serveProcs = @(Get-ProcessesAtPath -ExePath $CoveServeExe)
    if ($serveProcs.Count -gt 0) {
        $ids = ($serveProcs | ForEach-Object { $_.Id }) -join ", "
        Write-Ok "dev cove-serve.exe: RUNNING (PID: $ids)"
    } else {
        Write-Host "[dev-env] dev cove-serve.exe: stopped"
    }

    $desktopProcs = @(Get-ProcessesAtPath -ExePath $CoveExe)
    if ($desktopProcs.Count -gt 0) {
        $ids = ($desktopProcs | ForEach-Object { $_.Id }) -join ", "
        Write-Ok "dev cove.exe: RUNNING (PID: $ids)"
    } else {
        Write-Host "[dev-env] dev cove.exe: stopped"
    }

    $cliExe = $null
    if (Test-Path -LiteralPath $CoveServeExe) {
        $cliExe = $CoveServeExe
    } elseif (Test-Path -LiteralPath $CoveExe) {
        $cliExe = $CoveExe
    }
    if ($cliExe -and (Test-Path -LiteralPath $PrefsPath)) {
        Invoke-WithEnv -Vars @{ COVE_PREFS_PATH = $PrefsPath } -Script {
            $prevEap = $ErrorActionPreference
            $ErrorActionPreference = "Continue"
            try {
                $out = & $cliExe serve --status 2>&1
                $exitCode = $LASTEXITCODE
            } finally {
                $ErrorActionPreference = $prevEap
            }
            if ($exitCode -eq 0) {
                Write-Ok "Isolated service: $out"
            } else {
                Write-Host "[dev-env] Isolated service: stopped"
            }
        }
    }
}

function Stop-IsolatedService {
    param([string]$CliExe)
    if (-not $CliExe -or -not (Test-Path -LiteralPath $CliExe) -or -not (Test-Path -LiteralPath $PrefsPath)) {
        return
    }
    Invoke-WithEnv -Vars @{ COVE_PREFS_PATH = $PrefsPath } -Script {
        $prevEap = $ErrorActionPreference
        $ErrorActionPreference = "Continue"
        try {
            & $CliExe serve --stop *> $null
        } finally {
            $ErrorActionPreference = $prevEap
        }
    }
}

function Stop-DevBinary {
    param(
        [Parameter(Mandatory = $true)][string]$ExePath,
        [string[]]$WindowKeys = @(),
        [switch]$StopIsolatedService
    )
    $running = @(Get-ProcessesAtPath -ExePath $ExePath)
    if ($running.Count -gt 0) {
        if ($StopIsolatedService) {
            Stop-IsolatedService -CliExe $ExePath
            $running = @(Get-ProcessesAtPath -ExePath $ExePath)
        }
        foreach ($p in $running) {
            Write-Info "Stopping running $($p.ProcessName) (PID $($p.Id))..."
            Stop-Process -Id $p.Id -Force -ErrorAction SilentlyContinue
        }
        # Wait briefly for Windows to release the executable file handle before rebuilding.
        foreach ($p in $running) {
            try {
                Wait-Process -Id $p.Id -Timeout 5 -ErrorAction SilentlyContinue
            } catch {
                # Process already exited.
            }
        }
    }
    if (@($WindowKeys).Count -gt 0) {
        $tracked = Read-TrackedPids
        $changed = $false
        foreach ($key in $WindowKeys) {
            if ($tracked.ContainsKey($key)) {
                Stop-TrackedWindow -Entry $tracked[$key]
                $tracked.Remove($key)
                $changed = $true
            }
        }
        if ($changed) {
            if ($tracked.Count -gt 0) {
                Save-TrackedPids -Map $tracked
            } elseif (Test-Path -LiteralPath $PidsPath) {
                Remove-Item -LiteralPath $PidsPath -Force -ErrorAction SilentlyContinue
            }
        }
    }
}

function Stop-DevEnv {
    Write-Info "Stopping Cove local dev environment..."

    $cliExe = $null
    if (Test-Path -LiteralPath $CoveServeExe) {
        $cliExe = $CoveServeExe
    } elseif (Test-Path -LiteralPath $CoveExe) {
        $cliExe = $CoveExe
    }
    Stop-IsolatedService -CliExe $cliExe

    Stop-DevBinary -ExePath $CoveExe -WindowKeys @("desktop")
    Stop-DevBinary -ExePath $CoveServeExe -WindowKeys @("relay", "serve")

    $tracked = Read-TrackedPids
    foreach ($key in $tracked.Keys) {
        Stop-TrackedWindow -Entry $tracked[$key]
    }
    if (Test-Path -LiteralPath $PidsPath) {
        Remove-Item -LiteralPath $PidsPath -Force -ErrorAction SilentlyContinue
    }
    Write-Ok "Stopped."
}

function Reset-DevProfile {
    if (-not (Test-Path -LiteralPath $ProfileDir)) {
        return
    }
    if (-not $Force) {
        $answer = Read-Host "Reset isolated dev profile at '$ProfileDir'? [y/N]"
        if ($answer -notmatch '^(y|yes)$') {
            throw "Aborted profile reset."
        }
    }
    Write-Info "Resetting isolated dev profile: $ProfileDir"
    Remove-Item -LiteralPath $ProfileDir -Recurse -Force
}

$RelayHp = Split-HostPort -Addr $RelayAddr
$ServeHp = Split-HostPort -Addr $ServeAddr
$ClientRelayUrl = Get-ClientBaseUrl -ListenAddr $RelayAddr

if ($Stop -and $Status) {
    throw "Use either -Stop or -Status, not both."
}
if ($Stop) {
    Stop-DevEnv
    return
}
if ($Status) {
    Show-DevStatus -ClientRelayUrl $ClientRelayUrl
    return
}

if (-not (Test-Path -LiteralPath $BinDir)) {
    New-Item -ItemType Directory -Path $BinDir -Force | Out-Null
}

if ($ResetProfile) {
    Stop-DevEnv
    Reset-DevProfile
}

$needRelay = $Mode -in @("all", "relay", "headless")
$needHeadless = $Mode -eq "headless"
$needDesktop = $Mode -in @("all", "desktop")
$needServeExe = $needRelay -or $needHeadless

if ($NoBuild) {
    if ($needServeExe -and -not (Test-Path -LiteralPath $CoveServeExe)) {
        throw "Missing $CoveServeExe. Run without -NoBuild first."
    }
    if ($needDesktop -and -not (Test-Path -LiteralPath $CoveExe)) {
        throw "Missing $CoveExe. Run without -NoBuild first."
    }
} else {
    if ($needServeExe) {
        $existingServe = @(Get-ProcessesAtPath -ExePath $CoveServeExe)
        if ($existingServe.Count -gt 0) {
            Write-Warn "dev cove-serve.exe is running; stopping old process before rebuilding..."
            $serveKeys = @("relay", "serve")
            Stop-DevBinary -ExePath $CoveServeExe -WindowKeys $serveKeys
        }
        Build-Binary -Name "cove-serve.exe" -Package "./cmd/cove-serve" -OutPath $CoveServeExe
    }
    if ($needDesktop) {
        $existingDesktop = @(Get-ProcessesAtPath -ExePath $CoveExe)
        if ($existingDesktop.Count -gt 0) {
            Write-Warn "dev cove.exe is running; stopping old process before rebuilding..."
            Stop-DevBinary -ExePath $CoveExe -WindowKeys @("desktop") -StopIsolatedService
        }
        Build-Binary -Name "cove.exe" -Package "." -OutPath $CoveExe
    }
}

Get-OrCreateRelaySecret -Override $RelaySecret | Out-Null
Initialize-DevProfile -ClientRelayUrl $ClientRelayUrl

$tracked = Read-TrackedPids

if ($needRelay) {
    $health = Test-RelayHealth -BaseUrl $ClientRelayUrl
    if ($health) {
        Write-Warn "Relay is already responding at $ClientRelayUrl (version=$($health.version)); reusing existing relay."
    } else {
        $owners = @(Get-PortOwners -Port $RelayHp.Port)
        if ($owners.Count -gt 0) {
            throw "Port $($RelayHp.Port) is already in use by: $($owners -join ', '). Stop it or pass -RelayAddr."
        }
        $relayEntry = Start-ComponentWindow `
            -Key "relay" `
            -Title "Cove Dev - Relay ($RelayAddr)" `
            -ExePath $CoveServeExe `
            -ExeArgs @("relay", "--addr", $RelayAddr, "--public-url", $ClientRelayUrl) `
            -RelaySecretFile $SecretPath
        $tracked["relay"] = $relayEntry
        Save-TrackedPids -Map $tracked

        $ready = $false
        for ($i = 0; $i -lt 50; $i++) {
            if (Test-RelayHealth -BaseUrl $ClientRelayUrl) {
                $ready = $true
                break
            }
            Start-Sleep -Milliseconds 200
        }
        if ($ready) {
            Write-Ok "Relay is up: $ClientRelayUrl/health"
        } else {
            Write-Warn "Relay did not respond at $ClientRelayUrl/health within 10s. Check the Relay console window."
        }
    }
}

if ($needHeadless) {
    $owners = @(Get-PortOwners -Port $ServeHp.Port)
    if ($owners.Count -gt 0) {
        Write-Warn "Port $($ServeHp.Port) is already in use by: $($owners -join ', ')."
    }
    $serveArgs = @("--addr", $ServeAddr)
    foreach ($r in $Repo) {
        if (-not [string]::IsNullOrWhiteSpace($r)) {
            $serveArgs += @("--repo", $r)
        }
    }
    $serveEntry = Start-ComponentWindow `
        -Key "serve" `
        -Title "Cove Dev - Headless Serve ($ServeAddr)" `
        -ExePath $CoveServeExe `
        -ExeArgs $serveArgs `
        -PrefsFile $PrefsPath `
        -RelayUrl $ClientRelayUrl `
        -RelaySecretFile $SecretPath
    $tracked["serve"] = $serveEntry
    Save-TrackedPids -Map $tracked
    Write-Ok "Started headless cove-serve ($ServeAddr) connected to $ClientRelayUrl"
}

if ($needDesktop) {
    $owners = @(Get-PortOwners -Port $ServeHp.Port)
    if ($owners.Count -gt 0) {
        Write-Warn "Port $($ServeHp.Port) is already in use by: $($owners -join ', '). The isolated desktop resident mobile sync server may not bind to $ServeAddr."
    }
    $desktopEntry = Start-ComponentWindow `
        -Key "desktop" `
        -Title "Cove Dev - Desktop" `
        -ExePath $CoveExe `
        -ExeArgs @() `
        -PrefsFile $PrefsPath
    $tracked["desktop"] = $desktopEntry
    Save-TrackedPids -Map $tracked
    Write-Ok "Started desktop Cove with isolated profile: $PrefsPath"
}

Write-Host ""
Write-Host "=== Ready ===" -ForegroundColor Green
Write-Host "Mode:        $Mode"
if ($needRelay) {
    Write-Host "Relay URL:   $ClientRelayUrl (listen: $RelayAddr)"
    Write-Host "Health:      $ClientRelayUrl/health"
    if ($needHeadless -or $needDesktop) {
        $activeHostId = $DefaultRelayHostID
        try {
            $pj = [System.IO.File]::ReadAllText($PrefsPath, $Utf8NoBom) | ConvertFrom-Json
            if ($pj.PSObject.Properties["relay_host_id"] -and -not [string]::IsNullOrWhiteSpace([string]$pj.relay_host_id)) {
                $activeHostId = [string]$pj.relay_host_id
            }
        } catch {
            # Fall back to default host ID.
        }
        Write-Host "Host URL:    $ClientRelayUrl/h/$activeHostId"
    }
}
if ($needHeadless) {
    Write-Host "Serve Addr:  http://127.0.0.1:$($ServeHp.Port) (listen: $ServeAddr)"
}
Write-Host "Profile:     $PrefsPath"
Write-Host "Secret File: $SecretPath"
Write-Host "Status:      .\scripts\dev-env.ps1 -Status"
Write-Host "Stop:        .\scripts\dev-env.ps1 -Stop"
