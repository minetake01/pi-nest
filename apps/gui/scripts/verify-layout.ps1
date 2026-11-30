# Verify the drawn screens against the design's numbers.
#
# The design is drawn in `%TEMP%\pinest-mock` from `base.css`, whose scale this
# window now uses: 44-point title bar, 30-point tab strip, 272-point sidebar,
# 28-point list rows, 26-point event rows, 30-point turn headers, 760-point
# conversation column, 380/400-point inspectors, 34-point health and lens rows.
# This script renders the scenes that carry those parts and reads the app's own
# element tree, so the check is deterministic: no fonts, no GPU, no screenshot
# diffing.
#
# Where the design says "y", the app's y is measured from the content's top (the
# window's title bar is chrome the drawings do not have), so only sizes and the
# sidebar/column x are compared as absolutes.
#
# Usage: pwsh -File scripts/verify-layout.ps1 [-Out <dir>]

param(
    [string]$Out = (Join-Path $env:TEMP "pinest-verify")
)

$ErrorActionPreference = "Stop"
$gui = Split-Path -Parent $PSScriptRoot
$exe = Join-Path $gui "target\debug\pinest-gui.exe"
if (-not (Test-Path $exe)) { throw "build the app first: cargo build (in apps/gui)" }
New-Item -ItemType Directory -Force -Path $Out | Out-Null

# scene, key, what the design draws, expected width, expected height
$checks = @(
    @{ Scene = "design"; Key = "sidebar"; Width = 272; Height = $null; Part = "sidebar width (base.css .side 272)" }
    @{ Scene = "design"; Key = "sidebar-brand"; Width = 272; Height = 44; Part = "brand row (44)" }
    @{ Scene = "design"; Key = "sidebar-search"; Width = 272; Height = 34; Part = "search block (26 + 8)" }
    @{ Scene = "design"; Key = "inbox-ops"; Width = 272; Height = 28; Part = "nav row (28)" }
    @{ Scene = "design"; Key = "filter-all"; Width = $null; Height = 20; Part = "filter chip (20)" }
    @{ Scene = "design"; Key = "sec:要対応"; Width = 272; Height = 26; Part = "section label (26)" }
    @{ Scene = "design"; Key = "sec:実行中"; Width = 272; Height = 26; Part = "section label (26)" }
    @{ Scene = "design"; Key = "proj:pi-nest"; Width = 272; Height = 24; Part = "project label (24)" }
    @{ Scene = "design"; Key = "sidebar-footer"; Width = 272; Height = 30; Part = "sidebar footer (30)" }
    @{ Scene = "design"; Key = "main-header"; Width = 1168; Height = 44; Part = "title bar (44)" }
    @{ Scene = "design"; Key = "session-tabs"; Width = 1168; Height = 30; Part = "tab strip (30)" }
    @{ Scene = "design"; Key = "chat-column"; Width = 760; Height = $null; Part = "conversation column (760)" }
    @{ Scene = "design"; Key = "composer"; Width = 760; Height = $null; Part = "composer (760)" }
    @{ Scene = "trajectory"; Key = "traj-health"; Width = 1168; Height = 34; Part = "health line (34)" }
    @{ Scene = "trajectory"; Key = "traj-lens"; Width = 1168; Height = 34; Part = "lens row (34)" }
    @{ Scene = "trajectory"; Key = "traj-lanes"; Width = $null; Height = 102; Part = "ribbon (5*16 + 14 + 8)" }
    @{ Scene = "trajectory"; Key = "turn:1"; Width = 788; Height = 30; Part = "turn header (30)" }
    @{ Scene = "trajectory"; Key = "traj-detail"; Width = 380; Height = $null; Part = "trajectory inspector (380)" }
    @{ Scene = "ops"; Key = "ops-head"; Width = 1168; Height = 44; Part = "title bar (44)" }
    @{ Scene = "ops"; Key = "ops-tabs"; Width = 1168; Height = 30; Part = "tab strip (30)" }
    @{ Scene = "ops"; Key = "ops-alert"; Width = $null; Height = 30; Part = "alert strip (30)" }
    @{ Scene = "ops"; Key = "ops-detail"; Width = 400; Height = $null; Part = "ops inspector (400)" }
)

function Measure-Scene([string]$scene) {
    $png = Join-Path $Out ("{0}.png" -f $scene)
    $tree = Join-Path $Out ("{0}.json" -f $scene)
    & $exe --snap $png --tree $tree --scene $scene --size 1440x900 --scale 1 --theme dark 2>$null | Out-Null
    if ($LASTEXITCODE -ne 0) { throw "scene $scene failed to render" }
    $doc = Get-Content $tree -Raw | ConvertFrom-Json
    $map = @{}
    $walk = {
        param($node)
        if ($node.key) { $map[$node.key] = $node.bounds }
        foreach ($child in $node.children) { & $walk $child }
    }
    & $walk $doc.accessibility
    return $map
}

$scenes = @{}
foreach ($check in $checks) {
    if (-not $scenes.ContainsKey($check.Scene)) { $scenes[$check.Scene] = Measure-Scene $check.Scene }
}

$failures = 0
$missing = 0
"{0,-22}{1,-46}{2,10}{3,10}" -f "part", "design", "app", "delta"
"-" * 90
foreach ($check in $checks) {
    $bounds = $scenes[$check.Scene][$check.Key]
    if (-not $bounds) {
        "{0,-22}{1,-46}{2,10}{3,10}" -f $check.Key, $check.Part, "-", "MISSING"
        $missing++
        continue
    }
    $width = [int]$bounds[2]
    $height = [int]$bounds[3]
    $deltas = @()
    if ($null -ne $check.Width) { $deltas += ($width - $check.Width) }
    if ($null -ne $check.Height) { $deltas += ($height - $check.Height) }
    $worst = ($deltas | Measure-Object -Maximum -Property { [math]::Abs($_) }).Maximum
    if (-not $worst) { $worst = 0 }
    $status = if ($worst -le 1) { "ok" } else { "OFF" }
    if ($status -eq "OFF") { $failures++ }
    $shown = if ($null -ne $check.Width) { "{0}x{1}" -f $width, $height } else { "h={0}" -f $height }
    $expect = if ($null -ne $check.Width) { "{0}x{1}" -f $check.Width, ($check.Height ?? "?") } else { "h={0}" -f $check.Height }
    "{0,-22}{1,-46}{2,10}{3,10} {4}" -f $check.Key, $check.Part, $expect, $shown, $status
}
"-" * 90
"parts: {0}, missing: {1}, outside 1pt: {2}" -f $checks.Count, $missing, $failures
if ($missing -gt 0 -or $failures -gt 0) { exit 1 }
