#requires -Version 7
<#
.SYNOPSIS
    Builds the Hub for a 64-bit Raspberry Pi and installs it there as a service.
.DESCRIPTION
    The Hub is built for Linux arm64, uploaded over SSH and installed with its own
    user, data directory and automatic startup. The configuration in
    /etc/pi-nest-hub/hub.env must exist and is kept, as is the data. If the new Hub
    does not start or fails its checks, the previous release is started again.

    The data is not converted: a release that changes how it is stored needs its
    own steps.
.PARAMETER PiHost
    Host name or SSH alias of the Raspberry Pi. Its user needs sudo without a
    password.
.PARAMETER HubPort
    Port on which this computer should reach the Hub after the update.
.PARAMETER Deploy
    Without this switch, only the build and the remote preflight checks run.
.EXAMPLE
    pwsh ./scripts/update-pi-nest.ps1 my-pi
.EXAMPLE
    pwsh ./scripts/update-pi-nest.ps1 my-pi -Deploy
#>
param(
    [Parameter(Mandatory, Position = 0)][ValidatePattern('^[A-Za-z0-9]')][string]$PiHost,
    [int]$HubPort = 8080,
    [switch]$Deploy
)

$ErrorActionPreference = 'Stop'
Set-StrictMode -Version Latest

$Repo = (Get-Item (Join-Path $PSScriptRoot '..')).FullName
$Installer = Join-Path $PSScriptRoot 'install-pi-nest-hub.sh'
$SshOptions = @('-o', 'BatchMode=yes', '-o', 'ConnectTimeout=15')

function Invoke-Checked([string]$File, [string[]]$Arguments) {
    & $File @Arguments
    if ($LASTEXITCODE -ne 0) { throw "$File exited with $LASTEXITCODE" }
}
function Invoke-Pi([string]$Command) { Invoke-Checked 'ssh' ($SshOptions + $PiHost + $Command) }

$Version = (Get-Content -Raw -LiteralPath (Join-Path $Repo 'package.json') | ConvertFrom-Json).version
$BuildId = "v$Version-" + (Get-Date).ToUniversalTime().ToString('yyyyMMddTHHmmssfffZ')

$Architecture = Invoke-Pi 'uname -m'
if ($Architecture -ne 'aarch64') { throw "$PiHost reported architecture $Architecture" }
Invoke-Pi 'sudo -n test -f /etc/pi-nest-hub/hub.env'

$Binary = Join-Path $Repo 'backend/bin/pi-nest-hub'
$Before = @{ CGO_ENABLED = $env:CGO_ENABLED; GOOS = $env:GOOS; GOARCH = $env:GOARCH }
try {
    $env:CGO_ENABLED = '0'
    $env:GOOS = 'linux'
    $env:GOARCH = 'arm64'
    Invoke-Checked 'go' @(
        'build', '-C', (Join-Path $Repo 'backend'), '-trimpath', '-ldflags',
        "-s -w -X github.com/minetake01/pi-nest/backend/internal/version.Version=$Version",
        '-o', $Binary, './cmd/pi-nest-hub'
    )
} finally {
    foreach ($Name in $Before.Keys) { Set-Item "Env:$Name" $Before[$Name] }
}
$Hash = (Get-FileHash -LiteralPath $Binary -Algorithm SHA256).Hash.ToLowerInvariant()
Write-Host "Built PiNest Hub $Version for linux/arm64 ($($Hash.Substring(0, 12))...)"

if (-not $Deploy) {
    Write-Host "Preflight passed for $PiHost. Run again with -Deploy to install."
    exit 0
}

$Stage = Invoke-Pi 'mktemp -d /tmp/pi-nest-deploy-XXXXXXXX'
if ($Stage -notmatch '^/tmp/pi-nest-deploy-[A-Za-z0-9]{8}$') { throw "Unexpected staging folder: $Stage" }
try {
    Invoke-Checked 'scp' (@('-q') + $SshOptions + $Binary + $Installer + "${PiHost}:$Stage/")
    Invoke-Pi "sudo -n env VERSION='$Version' BUILD_ID='$BuildId' BINARY_SHA256='$Hash' STAGE_DIR='$Stage' bash '$Stage/install-pi-nest-hub.sh'"
} finally {
    & ssh @SshOptions $PiHost "rm -rf '$Stage'"
}

# Only the connection: Windows cannot check the Hub's kind of certificate, and
# the installer has already asked the Hub itself.
$Address = ((& ssh -G $PiHost) -match '^hostname ')[0].Substring('hostname '.Length)
$Client = [Net.Sockets.TcpClient]::new()
try {
    if (-not $Client.ConnectAsync($Address, $HubPort).Wait(5000)) { throw 'timed out' }
    Write-Host "This computer reaches the Hub at ${Address}:$HubPort"
} catch {
    Write-Warning "The Hub runs on $PiHost, but this computer cannot reach ${Address}:${HubPort}: $($_.Exception.Message)"
} finally {
    $Client.Dispose()
}
