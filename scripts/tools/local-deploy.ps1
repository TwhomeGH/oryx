#!/usr/bin/env pwsh
<#
.SYNOPSIS
    本地快速部署：建置 oryx:local、回報「目前容器實際用哪個 build」，並可一鍵重建。
.DESCRIPTION
    解決「改了碼、build 了，但容器還是跑舊 image」的困擾：
      * 建置時把 git 修訂與版本寫進映像標籤（oryx.revision/oryx.version）。
      * 回報正在執行的容器用的 image ID / revision / version，並和最新的 oryx:local 比對是否落後。
      * -Deploy 直接 docker compose up -d --force-recreate 以新映像重建（資料在 /data volume，不動）。
      * 建置前檢查生成的 API 參考／OpenAPI／版本紀錄；過期時自動重新產生（-Check 只警告）。

    設定（首次指定即記住）：帶 -ComposeDir 會把 compose 目錄（與 container/image）寫入
    scripts/tools/local-deploy.ini（已 gitignore），之後 -Deploy 不必再指定。

    用法：
      pwsh scripts/tools/local-deploy.ps1 -Deploy -ComposeDir "C:\path\to\compose"  # 首次：指定並記住
      pwsh scripts/tools/local-deploy.ps1 -Deploy                                   # 之後：直接用記住的目錄
      pwsh scripts/tools/local-deploy.ps1 -Deploy -SrsImage oryx-srs:local -SrsSource local  # 換自訂 SRS 核心
      pwsh scripts/tools/local-deploy.ps1 -Deploy -UpstreamSrs                     # 還原上游 SRS 核心
      pwsh scripts/tools/local-deploy.ps1 -Check                                    # 只回報（不建置/不重建）
      pwsh scripts/tools/local-deploy.ps1 -ComposeDir "C:\other" -Save              # 只更新設定
      pwsh scripts/tools/local-deploy.ps1                                           # 建置 + 回報
.PARAMETER Image
    映像標籤，預設 oryx:local。
.PARAMETER Container
    容器名稱，預設 oryx。
.PARAMETER SrsImage
SRS core image to build against (default: the Dockerfile's ARG SRS_IMAGE). A fork core must expose
the same layout; the build is tagged oryx:local-srs so oryx:local is never overwritten.

.PARAMETER SrsSource
Label shown in the UI footer/version API (upstream or local), used with -SrsImage.

.PARAMETER UpstreamSrs
Revert to the Dockerfile default SRS core (ossrs/srs:7) and clear any saved -SrsImage choice;
builds/deploys the normal oryx:local image. Cannot be combined with -SrsImage.

.PARAMETER ComposeDir
    docker-compose 所在目錄；指定後會記住供下次使用。
.PARAMETER Check
    只檢查映像／容器／原始碼的版本落差，不建置也不部署。
.PARAMETER Deploy
    建置後以 --force-recreate 重建容器，確保套用新映像。
.PARAMETER Save
    儲存本次的 -ComposeDir 設定。
.PARAMETER AllowWhileLive
    允許在有直播中的流時仍然建置/部署（預設拒絕）。部署會重建容器，
    SRS 重啟使所有推流與觀眾斷線，且建置期間的 CPU 競爭可能造成來源端音訊斷格。
.PARAMETER DryRun
    只印出將執行的動作，不實際變更。
.PARAMETER Help
    顯示說明。
#>
param(
    [string]$Image,
    [string]$Container,
    [string]$ComposeDir,
    # Build against an alternative SRS core image (e.g. a locally built fork). Defaults to the
    # upstream image baked into the Dockerfile; passing this also switches the default image tag so
    # a local-core build never overwrites the plain oryx:local.
    [string]$SrsImage,
    [string]$SrsSource,
    [switch]$UpstreamSrs,
    [switch]$Check,
    [switch]$Deploy,
    [switch]$Save,
    [switch]$AllowWhileLive,
    [switch]$DryRun
)

$ErrorActionPreference = 'Stop'
$repoRoot = (Resolve-Path (Join-Path $PSScriptRoot "..\..")).Path
$iniPath = Join-Path $PSScriptRoot 'local-deploy.ini'
$dockerfile = Join-Path $repoRoot 'Dockerfile'

# Dockerfile defaults: logged when no custom SRS core is selected so every deploy says which core it builds.
$defaultSrsImage = 'unknown'
$defaultSrsSource = 'unknown'
if (Test-Path $dockerfile) {
    $df = Get-Content $dockerfile -Raw
    if ($df -match '(?m)^ARG SRS_IMAGE=(\S+)') { $defaultSrsImage = $Matches[1] }
    if ($df -match '(?m)^ARG SRS_SOURCE=(\S+)') { $defaultSrsSource = $Matches[1] }
}

function Step($m) { Write-Host "==> $m" -ForegroundColor Cyan }

# --- Load saved settings (gitignored ini) ---
$saved = @{}
if (Test-Path $iniPath) {
    foreach ($line in Get-Content $iniPath) {
        if ($line -match '^\s*([^#=]+?)\s*=\s*(.*?)\s*$') { $saved[$Matches[1]] = $Matches[2] }
    }
}
$iniExists = Test-Path $iniPath
$srsExplicit = $PSBoundParameters.ContainsKey('SrsImage')
if ($UpstreamSrs -and $srsExplicit) {
    Write-Host '[失敗] -UpstreamSrs 不能與 -SrsImage 同時使用' -ForegroundColor Red; exit 1
}
if ($UpstreamSrs) {
    $SrsImage = ''
    $SrsSource = 'upstream'
} else {
    if (-not $SrsImage -and $saved['srsImage']) { $SrsImage = $saved['srsImage'] }
    if (-not $SrsSource -and $saved['srsSource']) { $SrsSource = $saved['srsSource'] }
    if (-not $SrsSource) { $SrsSource = if ($SrsImage) { 'local' } else { 'upstream' } }
}

# A local SRS core gets its own tag so it can never overwrite the upstream-core build. An explicit
# -Image still wins, and a previously saved image is only reused when no core was requested.
$imageExplicit = $PSBoundParameters.ContainsKey('Image')
if ($UpstreamSrs -and -not $imageExplicit) {
    $Image = 'oryx:local'
} elseif (-not $imageExplicit -and $SrsImage) {
    $Image = 'oryx:local-srs'
} elseif (-not $Image) {
    $Image = if ($saved['image']) { $saved['image'] } else { 'oryx:local' }
}
if (-not $Container) { $Container = if ($saved['container']) { $saved['container'] } else { 'oryx' } }
if (-not $ComposeDir -and $saved['composeDir']) { $ComposeDir = $saved['composeDir'] }

$effectiveSrsImage = if ($SrsImage) { $SrsImage } else { $defaultSrsImage }
$effectiveSrsSource = if ($SrsImage) { $SrsSource } else { $defaultSrsSource }
$srsOrigin = if ($SrsImage) { '自訂' } else { 'Dockerfile 預設' }

# Persist when ComposeDir is explicitly provided, on -Save, or when the SRS core choice is changed
# on an existing config; otherwise a custom core would become impossible to revert with one command.
$srsChanged = ($iniExists -and ($srsExplicit -or $UpstreamSrs))
if (-not $DryRun -and ($Save -or $PSBoundParameters.ContainsKey('ComposeDir') -or $srsChanged)) {
    $ini = "# local-deploy 設定（自動產生，已 gitignore）。`ncomposeDir=$ComposeDir`ncontainer=$Container`nimage=$Image`nsrsImage=$SrsImage`nsrsSource=$SrsSource`n"
    [IO.File]::WriteAllText($iniPath, $ini, (New-Object System.Text.UTF8Encoding $false))
    Write-Host "已儲存設定到 $iniPath（composeDir=$ComposeDir）" -ForegroundColor Green
    if ($Save) { exit 0 }
}

# --- Refuse to deploy while a stream is live ---
# Recreating the container restarts SRS: every publisher and viewer is disconnected, and the heavy
# build competes with ingest for CPU. Measured 2026-12-12: several redeploys during a live stream,
# then audio gaps around a restart. Deploying is a deliberate act, so require it explicitly.
if (-not $Check -and -not $AllowWhileLive) {
    $live = @()
    try {
        $running = docker ps --filter "name=^/$Container$" --format '{{.Names}}' 2>$null
        if ($running) {
            $live = @(docker exec $Container redis-cli hkeys SRS_STREAM_ACTIVE 2>$null |
                ForEach-Object { $_.Trim() } | Where-Object { $_ })
        }
    } catch {
        $live = @()
    }
    if ($live.Count -gt 0) {
        Write-Host "[拒絕] 目前有直播中的流：$($live -join ', ')" -ForegroundColor Red
        Write-Host "部署會重建容器（SRS 重啟、所有推流與觀眾斷線），建置期間的 CPU 負載也可能造成音訊斷格。" -ForegroundColor Yellow
        Write-Host "請收流後再部署；確定要中斷請加 -AllowWhileLive。" -ForegroundColor Yellow
        exit 1
    }
}

# --- Generated docs: check before build; regenerate in the working tree when stale ---
# Local images and the API browser bundle generated files too, so deploying a tree whose generated
# docs are stale would ship stale content. CI generates in its own runner; locally we regenerate
# only after the live-stream gate allowed the build, so a refused deploy never dirties the tree.
Step "檢查生成文件（API 參考／OpenAPI／版本記錄）"
$pythonCmd = $null
$pythonArgs = @()
if (Get-Command python -ErrorAction SilentlyContinue) {
    $pythonCmd = 'python'
} elseif (Get-Command py -ErrorAction SilentlyContinue) {
    $pythonCmd = 'py'
    $pythonArgs = @('-3')
}
$docScripts = @(
    @{ Name = 'API 參考 (docs/api-reference.md)'; Script = 'scripts/tools/gen-api-reference.py' },
    @{ Name = 'OpenAPI (openapi.json)'; Script = 'scripts/tools/gen-openapi.py' },
    @{ Name = '版本記錄 (release-notes.json)'; Script = 'scripts/tools/gen-release-notes.py' }
)
if (-not $pythonCmd) {
    Write-Host '[注意] 找不到 python，略過生成文件檢查' -ForegroundColor Yellow
} else {
    $staleDocs = @()
    foreach ($d in $docScripts) {
        $sp = Join-Path $repoRoot $d.Script
        if (-not (Test-Path $sp)) { continue }
        $null = & $pythonCmd @pythonArgs $sp --check 2>&1
        if ($LASTEXITCODE -ne 0) { $staleDocs += $d }
    }
    if ($staleDocs.Count -eq 0) {
        Write-Host '  生成文件沒有過期。' -ForegroundColor Green
    } else {
        $names = ($staleDocs | ForEach-Object { $_.Name }) -join ', '
        if ($Check) {
            Write-Host "[注意] 以下生成文件已過期：$names" -ForegroundColor Yellow
            Write-Host '  以非 -Check 執行 local-deploy 會自動重新產生；記得提交產生的變更。' -ForegroundColor Yellow
        } elseif ($DryRun) {
            Write-Host "[DryRun] 以下生成文件已過期，正式部署時會自動重新產生：$names" -ForegroundColor Yellow
        } else {
            Write-Host "[注意] 以下生成文件已過期，先自動重新產生：$names" -ForegroundColor Yellow
            foreach ($d in $staleDocs) {
                $sp = Join-Path $repoRoot $d.Script
                $genOut = & $pythonCmd @pythonArgs $sp 2>&1
                if ($LASTEXITCODE -eq 0) {
                    Write-Host "  已重新產生 $($d.Name)；記得將這些變更一起提交。" -ForegroundColor Yellow
                } else {
                    Write-Host "  [失敗] 重新產生 $($d.Name) 失敗：$($genOut -join ' ')" -ForegroundColor Red
                }
            }
        }
    }
}

# --- Read the source version + revision so the image carries them as labels ---
$version = 'unknown'
if (Test-Path (Join-Path $repoRoot 'platform\version.go')) {
    $m = (Get-Content (Join-Path $repoRoot 'platform\version.go') -Raw) -match 'const version = "([^"]+)"'
    if ($m) { $version = $Matches[1] }
}
$revision = (git -C $repoRoot rev-parse HEAD 2>$null); if (-not $revision) { $revision = 'unknown' }
$revision = $revision.Trim()
# The asset URLs use this as ?v=<revision>. An uncommitted tree keeps the same commit, so a cached
# player.css/api-docs.js would hide local edits; a per-build suffix makes every dirty build unique.
$dirty = (git -C $repoRoot status --porcelain 2>$null)
if ($dirty) {
    $revision = "$revision-dirty-$(Get-Date -Format 'yyMMddHHmmss')"
}
Write-Host "source: version=$version revision=$($revision.Substring(0, [Math]::Min(12, $revision.Length)))"

# --- Build the local image with build labels ---
if (-not $Check) {
    Step "建置 $Image（含 revision/version 標籤）"
    Write-Host "SRS 核心：$effectiveSrsImage（source=$effectiveSrsSource，$srsOrigin）" -ForegroundColor Yellow
    $buildArgs = @('build', '-t', $Image,
        '--label', "oryx.revision=$revision",
        '--label', "oryx.version=$version",
        '--build-arg', "ORYX_REVISION=$revision",
        '--build-arg', 'ORYX_CHANNEL=local')
    if ($SrsImage) {
        $buildArgs += @('--build-arg', "SRS_IMAGE=$SrsImage", '--build-arg', "SRS_SOURCE=$SrsSource")
    }
    $buildArgs += $repoRoot

    if ($DryRun) {
        Write-Host "[DryRun] docker $($buildArgs -join ' ')"
    } else {
        & docker @buildArgs
        if ($LASTEXITCODE -ne 0) { Write-Host '[失敗] docker build 失敗' -ForegroundColor Red; exit 1 }
    }
}

# --- Describe an image: id + revision + version labels ---
function Describe-Image($ref) {
    $id = $ref
    if (-not $ref.StartsWith('sha256:')) {
        $id = (docker image inspect $ref --format '{{.Id}}' 2>$null)
    }
    if (-not $id) { return $null }
    $rev = (docker image inspect $id --format '{{index .Config.Labels "oryx.revision"}}' 2>$null)
    $ver = (docker image inspect $id --format '{{index .Config.Labels "oryx.version"}}' 2>$null)
    $created = (docker image inspect $id --format '{{.Created}}' 2>$null)
    $srsImage = (docker image inspect $id --format '{{index .Config.Labels "org.opencontainers.image.srs.image"}}' 2>$null)
    $srsSource = (docker image inspect $id --format '{{index .Config.Labels "org.opencontainers.image.srs.source"}}' 2>$null)
    if ($srsImage) { $srsImage = $srsImage.Trim() }
    if ($srsSource) { $srsSource = $srsSource.Trim() }
    return [pscustomobject]@{ Id = $id; Rev = $rev; Ver = $ver; Created = $created; SrsImage = $srsImage; SrsSource = $srsSource }
}

$local = Describe-Image $Image
$running = $null
if ((docker ps -a --filter "name=^/$Container$" --format '{{.Names}}') -eq $Container) {
    $runningId = (docker inspect $Container --format '{{.Image}}' 2>$null)
    $runningImage = (docker inspect $Container --format '{{.Config.Image}}' 2>$null)
    $running = Describe-Image "$runningId"
    if ($running) { $running | Add-Member -NotePropertyName Ref -NotePropertyValue $runningImage }
}

Step "目前狀態"
# Compare the build target against the CURRENT source revision: "一致" between image and
# container alone can be mistaken for "running the latest local code", so a source change that
# has not been rebuilt is reported explicitly.
$targetStale = $local -and $local.Rev -and ($local.Rev -ne $revision)
if ($local) {
    $tf = if ($targetStale) { '落後源碼 -> 需重建' } else { "= 源碼 $($revision.Substring(0, [Math]::Min(12, $revision.Length)))" }
    $localSrs = if ($local.SrsImage) { "$($local.SrsImage) ($($local.SrsSource))" } else { 'n/a' }
    Write-Host ("  build target : {0}  ({1})  rev={2}  version={3}  srs={4}  -> {5}" -f $Image, $local.Id.Substring(7, 12), $(if ($local.Rev) { $local.Rev.Substring(0, [Math]::Min(12, $local.Rev.Length)) } else { 'n/a' }), $local.Ver, $localSrs, $tf) -ForegroundColor $(if ($targetStale) { 'Yellow' } else { 'Green' })
} else {
    Write-Host "  build target : （尚無 $Image，需先建置）" -ForegroundColor Yellow
}
if ($running) {
    $stale = $local -and ($running.Id -ne $local.Id)
    $flag = if ($stale) { '落後 build target（需 -Deploy 重建）' } elseif ($targetStale) { '= build target，但源碼已更新（需重建）' } else { '= 最新源碼' }
    $runningSrs = if ($running.SrsImage) { "$($running.SrsImage) ($($running.SrsSource))" } else { 'n/a（舊 build 無標籤）' }
    Write-Host ("  容器 {0,-6}: image={1}  ({2})  rev={3}  version={4}  srs={5}  -> {6}" -f $Container, $running.Ref, $running.Id.Substring(7, 12), $(if ($running.Rev) { $running.Rev.Substring(0, [Math]::Min(12, $running.Rev.Length)) } else { 'n/a（舊 build 無標籤）' }), $running.Ver, $runningSrs, $flag) -ForegroundColor $(if ($stale -or $targetStale) { 'Yellow' } else { 'Green' })
} else {
    Write-Host "  找不到執行中的容器 '$Container'。" -ForegroundColor DarkYellow
}

# --- Recreate via docker compose ---
if ($Deploy) {
    if (-not $ComposeDir) {
        Write-Host "[失敗] 未指定 compose 目錄（用 -ComposeDir 指定一次即會記住）" -ForegroundColor Red; exit 1
    }
    $composeFile = Join-Path $ComposeDir 'docker-compose.yml'
    if (-not (Test-Path $composeFile)) { Write-Host "[失敗] 找不到 $composeFile（用 -ComposeDir 指定）" -ForegroundColor Red; exit 1 }

    # The compose file pins an image name. When we built something else (e.g. a core-swapped
    # oryx:local-srs), deploy through a tiny override file rather than editing the user's compose:
    # without this the build exists but the container keeps running the old image.
    $composeOverride = Join-Path $ComposeDir '.oryx-image-override.yml'
    $service = $null
    $pinnedImage = $null
    $composeLines = Get-Content $composeFile
    for ($i = 0; $i -lt $composeLines.Count; $i++) {
        if ($composeLines[$i] -match '^\s*image:\s*(\S+)\s*$') {
            $pinnedImage = $Matches[1]
            for ($j = $i - 1; $j -ge 0; $j--) {
                if ($composeLines[$j] -match '^  ([A-Za-z0-9_.-]+):\s*$') { $service = $Matches[1]; break }
            }
            break
        }
    }
    $useOverride = $service -and $pinnedImage -and ($pinnedImage -ne $Image)
    if ($useOverride -and -not $DryRun) {
        $body = "services:`n  ${service}:`n    image: $Image`n"
        [IO.File]::WriteAllText($composeOverride, $body, (New-Object System.Text.UTF8Encoding $false))
        Write-Host "compose 固定 image=$pinnedImage，改用覆寫檔部署 $Image（服務 $service）" -ForegroundColor Yellow
    } elseif (-not $useOverride -and -not $DryRun -and (Test-Path $composeOverride)) {
        Remove-Item $composeOverride -Force
    }

    Step "docker compose up -d --force-recreate（重建容器，/data 不動）: $ComposeDir"
    $composeArgs = @('compose')
    if ($useOverride) { $composeArgs += @('-f', 'docker-compose.yml', '-f', (Split-Path $composeOverride -Leaf)) }
    $composeArgs += @('up', '-d', '--force-recreate')

    if ($DryRun) {
        Write-Host "[DryRun] cd $ComposeDir && docker $($composeArgs -join ' ')"
    } else {
        Push-Location $ComposeDir
        try {
            & docker @composeArgs
            if ($LASTEXITCODE -ne 0) { Write-Host '[失敗] docker compose 失敗' -ForegroundColor Red; exit 1 }
        } finally { Pop-Location }
        $ok = Describe-Image (docker inspect $Container --format '{{.Image}}' 2>$null)
        if ($ok -and $local -and $ok.Id -eq $local.Id) {
            Write-Host "完成：$Container 現在跑的就是最新 build（rev=$($local.Rev.Substring(0, [Math]::Min(12, $local.Rev.Length))), version=$($local.Ver)）。" -ForegroundColor Green
            $okSrs = if ($ok.SrsImage) { "$($ok.SrsImage)（source=$($ok.SrsSource)）" } else { '未知（映像無 SRS 標籤）' }
            Write-Host "SRS 核心（執行中容器）：$okSrs" -ForegroundColor Green
            if ($ok.SrsImage -and $ok.SrsImage -ne $effectiveSrsImage) {
                Write-Host "[注意] 執行中容器的 SRS 核心 $($ok.SrsImage) 與本次建置 $effectiveSrsImage 不同" -ForegroundColor Yellow
            }
        } else {
            Write-Host "完成重建（請再跑一次 -Check 確認）。" -ForegroundColor Yellow
        }
    }
} elseif ($targetStale) {
    Write-Host "提示：build target 落後源碼，跑一次本腳本（不加 -Check）即會重建最新映像。" -ForegroundColor Yellow
} elseif ($running -and $local -and $running.Id -ne $local.Id) {
    Write-Host "提示：容器落後，加 -Deploy 即可用最新 build 重建。" -ForegroundColor Yellow
}
