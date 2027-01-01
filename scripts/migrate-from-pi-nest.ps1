#requires -Version 7
<#
.SYNOPSIS
    Moves what PiNest kept on this Windows PC to where Pod Harness looks for it.
.DESCRIPTION
    Needed once on each PC that ran the app or the node under its old name. Quit
    the app from the tray first. The registration, the sessions and the settings
    stay as they are; only their folders get new names:

        ~/.pi-nest/node                     -> ~/.pod-harness/node
        %LOCALAPPDATA%/dev.pinest.desktop   -> %LOCALAPPDATA%/dev.pod-harness.desktop

    Anything else in ~/.pi-nest is not used any more and is left alone.
.PARAMETER UserFolder
    The home folder. Another one is only useful to try this on a copy.
.PARAMETER LocalData
    The folder of the apps' local data, likewise.
#>
param(
    [string]$UserFolder = $HOME,
    [string]$LocalData = $env:LOCALAPPDATA
)

$ErrorActionPreference = 'Stop'
Set-StrictMode -Version Latest

$OldNode = Join-Path $UserFolder '.pi-nest\node'
$NewNode = Join-Path $UserFolder '.pod-harness\node'
$Moves = @(
    @{ From = Join-Path $LocalData 'dev.pinest.desktop'; To = Join-Path $LocalData 'dev.pod-harness.desktop' }
    @{ From = $OldNode; To = $NewNode }
) | Where-Object { Test-Path -LiteralPath $_.From }

if (-not $Moves) {
    Write-Host '移すデータはありません。'
    exit 0
}
foreach ($Move in $Moves) {
    if (Test-Path -LiteralPath $Move.To) { throw "移す先がすでにあります。何も変更していません: $($Move.To)" }
}
# A node at work holds its record open, and would go on writing to it.
$Record = Join-Path $OldNode 'record.sqlite'
if (Test-Path -LiteralPath $Record) {
    try { [IO.File]::Open($Record, 'Open', 'ReadWrite', 'None').Dispose() }
    catch { throw "ノードが動作中です。トレイのアイコンのメニューから「終了」を選んでから、もう一度実行してください。何も変更していません: $($_.Exception.Message)" }
}

$Done = [Collections.Generic.List[hashtable]]::new()
try {
    foreach ($Move in $Moves) {
        $null = New-Item -ItemType Directory -Force -Path (Split-Path $Move.To)
        [IO.Directory]::Move($Move.From, $Move.To)
        $Done.Add($Move)
    }
} catch {
    foreach ($Move in $Done) { [IO.Directory]::Move($Move.To, $Move.From) }
    throw "データを移せませんでした。元の場所に戻しました: $($_.Exception.Message)"
}

# Sessions without a project work in a folder inside the one that moved.
$Sessions = Join-Path $NewNode 'sessions'
if (Test-Path -LiteralPath $Sessions) {
    $OldText = (ConvertTo-Json "$OldNode\").Trim('"')
    $NewText = (ConvertTo-Json "$NewNode\").Trim('"')
    foreach ($File in Get-ChildItem -LiteralPath $Sessions -Filter '*.json' -File) {
        $Text = [IO.File]::ReadAllText($File.FullName)
        $Changed = $Text.Replace($OldText, $NewText, [StringComparison]::OrdinalIgnoreCase)
        if ($Changed -cne $Text) { [IO.File]::WriteAllText($File.FullName, $Changed) }
    }
}

foreach ($Move in $Moves) { Write-Host "$($Move.From) -> $($Move.To)" }
Write-Host '移行が終わりました。Pod Harness を起動してください。'
