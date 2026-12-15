#Requires -Version 5.1
<#
.SYNOPSIS
    同時跑「長期連線」與「新連線」兩個唯讀 FLV reader，用來分辨來源、SRS 交付與量測方法。

.DESCRIPTION
    對同一個 HTTP-FLV 來源開兩個獨立 reader：
      * long-lived：盡早連上，持續讀完整段；它的後段窗口沒有緩衝可追。
      * fresh：延遲 --FreshAfterSeconds 才連上；它一開始會吃到 SRS 的 GOP cache／consumer queue。
    兩者的「內容速率」（PTS 間隔）應相同；若 fresh 的交付速率明顯高於內容速率，代表它在追趕緩衝，
    不能拿 media/wall 判定來源時間軸。輸出放在 --Out 下的 long/ 與 fresh/ 子目錄。

    工具只讀取，不推流、不改 Oryx、不改 App。請在收流後或測試串流上執行。

.PARAMETER URL
    HTTP-FLV URL，例如 http://localhost:882/live/livestream.flv

.PARAMETER Duration
    每個 reader 的觀測秒數（預設 300）。

.PARAMETER FreshAfterSeconds
    fresh reader 延遲連線的秒數（預設 240）。

.PARAMETER Out
    輸出根目錄（預設 .tmp/audio-ab）。

.PARAMETER App
    Oryx app 名稱（預設 live）。

.PARAMETER Stream
    Oryx stream 名稱，用於 ingest／事件對時。

.PARAMETER ApiBase
    Oryx 位址（預設 http://localhost:882）。

.PARAMETER Token
    平台 root token（預設讀環境變數 ORYX_TOKEN）。

.PARAMETER WaitForStreamSeconds
    等待串流可讀取的最長秒數（預設 600）；可先啟動腳本再開台。

.EXAMPLE
    pwsh scripts/tools/stream-audio-ab.ps1 -URL http://localhost:882/live/livestream.flv `
        -Stream livestream -Token $env:ORYX_TOKEN
#>
param(
    [Parameter(Mandatory = $true)][string]$URL,
    [int]$Duration = 300,
    [int]$FreshAfterSeconds = 240,
    [string]$Out = ".tmp/audio-ab",
    [string]$App = "live",
    [string]$Stream = "",
    [string]$ApiBase = "http://localhost:882",
    [string]$Token = $env:ORYX_TOKEN,
    [int]$WaitForStreamSeconds = 600
)

$ErrorActionPreference = "Stop"
$root = Split-Path -Parent (Split-Path -Parent $PSScriptRoot)
$watch = Join-Path $root "scripts\tools\stream-audio-watch.py"
if (-not (Test-Path $watch)) { throw "找不到 $watch" }

$longDir = Join-Path $Out "long"
$freshDir = Join-Path $Out "fresh"
New-Item -ItemType Directory -Force -Path $longDir, $freshDir | Out-Null

function Start-Reader {
    param([string]$Label, [string]$Dir, [int]$Delay, [int]$Warmup, [int]$Seconds)
    $argv = @(
        $watch,
        "--url", $URL,
        "--duration", "$Seconds",
        "--window", "10",
        "--warmup", "$Warmup",
        "--all-windows",
        "--pre", "15",
        "--post", "10",
        "--out", $Dir,
        "--label", $Label,
        "--app", $App,
        "--api-base", $ApiBase
    )
    if ($Stream) { $argv += @("--stream", $Stream) }
    if ($Token) { $argv += @("--token", $Token) }
    if ($Delay -gt 0) { $argv += @("--connect-delay", "$Delay") }
    Start-Process -FilePath "python" -ArgumentList $argv -NoNewWindow -PassThru
}

# Wait for the publisher so the operator can start this script before going live. The long-lived
# reader then attaches at the first moment the stream exists, which keeps its later windows free of
# any "started late" bias.
$deadline = (Get-Date).AddSeconds($WaitForStreamSeconds)
while ($true) {
    try {
        $head = Invoke-WebRequest -Uri $URL -Method Head -UseBasicParsing -TimeoutSec 3
        if ($head.StatusCode -eq 200) { break }
    } catch { }
    if ((Get-Date) -gt $deadline) {
        throw "等待串流逾時（$WaitForStreamSeconds 秒）：$URL 仍無法讀取。請確認已推流，或加大 -WaitForStreamSeconds。"
    }
    Start-Sleep -Seconds 2
}

# Long-lived reader attaches first; the fresh reader attaches later, mid-stream.
$long = Start-Reader -Label "long-lived" -Dir $longDir -Delay 0 -Warmup 15 -Seconds ($FreshAfterSeconds + $Duration)
Write-Host ("long-lived reader pid={0}" -f $long.Id)
$fresh = Start-Reader -Label "fresh" -Dir $freshDir -Delay $FreshAfterSeconds -Warmup 0 -Seconds $Duration
Write-Host ("fresh reader pid={0}, connects after {1}s" -f $fresh.Id, $FreshAfterSeconds)

Wait-Process -Id $long.Id, $fresh.Id
Write-Host "=== summaries ==="
Get-ChildItem $longDir, $freshDir -Filter "summary-*.json" |
    Sort-Object LastWriteTime |
    ForEach-Object { Write-Host $_.FullName; Get-Content $_.FullName -Raw }

Write-Host "=== content vs delivery (anomaly windows) ==="
Get-ChildItem $longDir, $freshDir -Filter "anomaly-*.json" |
    Sort-Object LastWriteTime |
    ForEach-Object {
        $j = Get-Content $_.FullName -Raw | ConvertFrom-Json
        $w = $j.window
        "{0} content={1}/s delivery={2}/s ratio={3} backlog={4} anomalies={5}" -f `
            $_.Name, $w.contentPerSec, $w.deliveryPerSec, $w.deliveryContentRatio, $w.backlog, ($j.anomalies -join ",")
    }

