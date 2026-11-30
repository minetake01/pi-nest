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
# The window draws no band of its own above the content, so the drawing's
# positions are the window's: where a part has an X or Y below, the app's is
# compared too. The positions were read from the drawings in a browser at
# 1440x900 (`getBoundingClientRect`).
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

# scene, key, what the design draws, expected x/y (where the drawing fixes
# them) and width/height
$checks = @(
    @{ Scene = "design"; Key = "sidebar"; X = 0; Y = 0; Width = 272; Height = $null; Part = "sidebar (base.css .side 272)" }
    @{ Scene = "design"; Key = "sidebar-brand"; X = 0; Y = 0; Width = 272; Height = 44; Part = "brand row (44)" }
    @{ Scene = "design"; Key = "sidebar-search"; X = 0; Y = 44; Width = 272; Height = 34; Part = "search block (26 + 8)" }
    @{ Scene = "design"; Key = "inbox-ops"; X = 0; Y = 78; Width = 272; Height = 28; Part = "nav row (28)" }
    @{ Scene = "design"; Key = "filter-all"; X = 12; Y = 110; Width = $null; Height = 20; Part = "filter chip (20)" }
    @{ Scene = "design"; Key = "sec:要対応"; X = 0; Y = 138; Width = 272; Height = 26; Part = "section label (26)" }
    @{ Scene = "design"; Key = "sec:実行中"; X = 0; Y = 192; Width = 272; Height = 26; Part = "section label (26)" }
    @{ Scene = "design"; Key = "sec:最近"; X = 0; Y = 302; Width = 272; Height = 26; Part = "section label (26)" }
    @{ Scene = "design"; Key = "proj:pi-nest"; X = 0; Y = 328; Width = 272; Height = 24; Part = "project label (24)" }
    @{ Scene = "design"; Key = "sidebar-footer"; X = 0; Y = 870; Width = 272; Height = 30; Part = "sidebar footer (30)" }
    @{ Scene = "design"; Key = "main-header"; X = 272; Y = 0; Width = 1168; Height = 44; Part = "title bar (44)" }
    @{ Scene = "design"; Key = "session-tabs"; X = 272; Y = 44; Width = 1168; Height = 30; Part = "tab strip (30)" }
    @{ Scene = "design"; Key = "chat-column"; X = 476; Y = 74; Width = 760; Height = 710; Part = "conversation column (760)" }
    @{ Scene = "design"; Key = "composer"; X = 476; Y = 784; Width = 760; Height = 84; Part = "composer (40 + 26 + 16 + 2)" }
    @{ Scene = "design"; Key = "chat-under"; X = $null; Y = 872; Width = $null; Height = 20; Part = "status line (20)" }
    @{ Scene = "trajectory"; Key = "traj-health"; X = 272; Y = 74; Width = 1168; Height = 34; Part = "health line (34)" }
    @{ Scene = "trajectory"; Key = "traj-lens"; X = 272; Y = 108; Width = 1168; Height = 34; Part = "lens row (34)" }
    @{ Scene = "trajectory"; Key = "traj-lanes"; X = 288; Y = 142; Width = 1136; Height = 104; Part = "ribbon (5*16 + 14 + 8 + 2)" }
    @{ Scene = "trajectory"; Key = "turn:1"; X = 272; Y = 255; Width = 788; Height = 30; Part = "turn header (30)" }
    @{ Scene = "trajectory"; Key = "traj-detail"; X = 1060; Y = 255; Width = 380; Height = $null; Part = "trajectory inspector (380)" }
    @{ Scene = "ops"; Key = "ops-head"; X = 272; Y = 0; Width = 1168; Height = 44; Part = "title bar (44)" }
    @{ Scene = "ops"; Key = "ops-tabs"; X = 272; Y = 44; Width = 1168; Height = 30; Part = "tab strip (30)" }
    @{ Scene = "ops"; Key = "ops-alert"; X = 288; Y = 86; Width = 736; Height = 30; Part = "alert strip (30)" }
    @{ Scene = "ops"; Key = "ops-detail"; X = 1040; Y = 74; Width = 400; Height = $null; Part = "ops inspector (400)" }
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
    if ($null -ne $check.X) { $deltas += ([int]$bounds[0] - $check.X) }
    if ($null -ne $check.Y) { $deltas += ([int]$bounds[1] - $check.Y) }
    if ($null -ne $check.Width) { $deltas += ($width - $check.Width) }
    if ($null -ne $check.Height) { $deltas += ($height - $check.Height) }
    $worst = ($deltas | Measure-Object -Maximum -Property { [math]::Abs($_) }).Maximum
    if (-not $worst) { $worst = 0 }
    $status = if ($worst -le 1) { "ok" } else { "OFF" }
    if ($status -eq "OFF") { $failures++ }
    $shown = "{0},{1} {2}x{3}" -f [int]$bounds[0], [int]$bounds[1], $width, $height
    $expect = "{0},{1} {2}x{3}" -f ($check.X ?? "?"), ($check.Y ?? "?"), ($check.Width ?? "?"), ($check.Height ?? "?")
    "{0,-18}{1,-34}{2,22}{3,22} {4}" -f $check.Key, $check.Part, $expect, $shown, $status
}
"-" * 90
"parts: {0}, missing: {1}, outside 1pt: {2}" -f $checks.Count, $missing, $failures
if ($missing -gt 0 -or $failures -gt 0) { exit 1 }
