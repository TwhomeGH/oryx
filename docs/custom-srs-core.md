# 自訂 SRS 核心替換

> 一句話：Oryx 的 SRS 核心是**映像輸入**（Dockerfile 的 `ARG SRS_IMAGE`），不是綁死在原始碼裡；你可以用自己的 SRS 映像重建 Oryx，但不能直接拿不相容的映像硬換。

## 快速入口

| 操作 | VS Code Task（`Terminal → Run Task…`） | 指令 |
| --- | --- | --- |
| 用自訂 SRS 核心建置並部署 | `SRS core: deploy custom image` | `pwsh scripts\tools\local-deploy.ps1 -Deploy -SrsImage <image> -SrsSource local` |
| 還原成上游核心 | `SRS core: revert to upstream` | `pwsh scripts\tools\local-deploy.ps1 -Deploy -UpstreamSrs` |
| 只看目前部署版本 | `Local deploy: status check` | `pwsh scripts\tools\local-deploy.ps1 -Check` |

第一次使用本地部署若尚未設定 compose 目錄，先加一次 `-ComposeDir "C:\path\to\compose"`；之後會記住。

`SRS core: deploy custom image` 會先請你輸入映像名稱（例：`oryx-srs:local`、`ossrs/srs:v8.0-d4`），並把選擇記在 gitignored 的 `scripts/tools/local-deploy.ini`。`SRS core: revert to upstream` 會清掉這個選擇、改回 `oryx:local` 與 Dockerfile 預設的 `ossrs/srs:7`。

## 手動建置（不經 local-deploy）

```powershell
# 用自訂 SRS 核心建置一個獨立的 Oryx 映像
docker build `
  --build-arg SRS_IMAGE=oryx-srs:local `
  --build-arg SRS_SOURCE=local `
  --build-arg ORYX_CHANNEL=local `
  -t oryx:local-srs .
```

`SRS_IMAGE` 預設是 `ossrs/srs:7`；`SRS_SOURCE` 只用於標示來源（`upstream`／`local`），不是安全性證明。

> 這個替換需要能建置 Oryx 映像的環境（本 repo 或你自己的 Dockerfile 包一層）；只拉 GHCR 映像、不改 Dockerfile 的話無法單獨換核心。

## 切換後怎麼確認

1. **映像身分**：`/terraform/v1/mgmt/versions` 會回傳 `srsVersion`、`srsSource`、`srsImage`；頁尾會顯示 `SRS 7.0.218 (local)`（上游核心不帶 `(local)`）；控制台 → 診斷 → 建構資訊也會列出。
   部署日誌（`local-deploy.ps1 -Deploy` 的 console）與 `-Check` 狀態列也會印出 `SRS 核心：<image>（source=<upstream|local>，自訂／Dockerfile 預設）`，部署完成後再確認執行中容器的核心；若與本次建置不同會顯示 `[注意]`。
2. **能力解析檢查**：`POST /terraform/v1/mgmt/core/capabilities`（需登入 token）回傳核心型別、版本、映像來源、相容性判定（相容／部分相容／不相容）與能力矩陣；在「元件管理」頁的「RTMP 核心能力」卡片看各項必要／選用徽章與缺少時的影響。舊端點 `POST /terraform/v1/mgmt/srs/capabilities` 保留相容。它用 `srs -t -c` 做解析級檢查，不影響運行中的服務。
3. **實際契約驗證**：在「元件管理」頁按「執行自我檢測」（`POST /terraform/v1/mgmt/core/selftest`，`action=start`／`status`），它會用專用測試流實際檢查核心 API、hooks、HTTP-FLV、HLS 與踢除 API，並自動清理測試流、事件與 HLS 檔案；結果會保留在 Redis 供下次開啟頁面查看。也可在 Git Bash 執行 `scripts/tools/srs-contract.sh`，以同一組檢查打運行中的容器。解析通過不代表執行期一定相容，兩者都要看。

## 自訂映像必須維持的契約

自訂 SRS 核心必須是 Linux/amd64 映像，且保持以下介面；少了任一項 Oryx 的對應功能就會壞：

| 契約 | 用途 |
| --- | --- |
| `/usr/local/srs/objs/srs -c <conf>` | 啟動核心 |
| HTTP API `:1985`：`/api/v1/versions`、`summaries`、`streams`、`clients`、`DELETE /api/v1/clients/{id}` | 監控、踢除、選流 |
| `http_hooks`：`on_publish`／`on_unpublish`／`on_play`／`on_stop`／`on_hls` 與 payload 欄位 | 生命週期事件、錄影、播放事件 |
| `http_remux` FLV 與 HLS/DVR 的 `on_hls` 路徑 | 播放、轉播拉流、錄影 |
| `rtc_server { listen, candidate }` 與 vhost `rtc { rtmp_to_rtc, rtc_to_rtmp }` | WebRTC |
| `publish.normal_timeout`、`play { queue_length, mw_latency, time_jitter }`、`min_latency`、`tcp_nodelay` | 推流逾時、延遲與佇列行為 |
| 發佈 URL 的 `?secret=` 驗證 | 推流驗證 |

完整比對可用 `platform/srs-capability.go` 與 `scripts/tools/srs-contract.sh`；新增核心後先跑這兩項，再測 forward 整合測試。

## 回退

- 本機：執行 `SRS core: revert to upstream`，或 `pwsh scripts\tools\local-deploy.ps1 -Deploy -UpstreamSrs`；它會清掉記住的自訂核心、重建 `oryx:local`、移除 compose 的 `.oryx-image-override.yml`。
- 自訂映像本身不會覆蓋 `oryx:local`：`local-deploy` 會用獨立的 `oryx:local-srs`，並透過 compose override 檔切換，不動你原本的 compose。
- 正式環境／已部署映像：回到上一版 `oryx` 的 pin 或 `:sha-*`（見 [rollback.md](rollback.md)）。

## 已知邊界

- `local-deploy -Deploy` 在有活躍推流時會拒絕重建；確定要中斷請加 `-AllowWhileLive`。
- 這裡的替換只影響本機建置／部署；CI 發佈的 GHCR 映像仍使用 Dockerfile 預設的 `ossrs/srs:7`，不會把自訂核心推成正式 `:latest`。
- 自訂核心若改變 config 語意、API 回傳或 hook payload，`srs-contract.sh` 與整合測試可能過不了；不要只看 `srs -v` 或頁尾版本。
- 上游 `ossrs/srs` 8.0 目前是 dev 線；用同一機制可做隔離試用（`-SrsImage ossrs/srs:v8.0-d4`），但不要直接進正式 release，驗證與回退見上述流程。
- `F:\srs`（srs-win）的 Linux 建置仍在驗證中，尚未被視為可直接替換的核心；見 `TODO.md` 的 SRS 評估項目。

## 相關文件

- [版本體系與升級指南](version-and-upgrade.md)
- [本地打包 Docker 映像](local-build.md)
- [SRS 分離部署配置說明](srs-host-separation.md)
- [映像回退指南](rollback.md)
- [診斷工作階段](diagnostic-session.md)
