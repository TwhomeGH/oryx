# Fork 定位與贊助管道說明

> 本文件回答兩個問題：**你正在使用的這個 Oryx 和原項目是什麼關係？贊助應該給誰？**
>
> 最後核對：**2026-11-27**。以下數字取自 GitHub API 與本地 `git`（`git merge-base`、`git rev-list --count`），
> 不是印象。

---

## 1. 兩個獨立專案，只是有共同祖先

本倉庫 `TwhomeGH/oryx` 起源於 [ossrs/oryx](https://github.com/ossrs/oryx) 的 fork，但**現在已經是獨立的產品線**。

| 項目 | 本 fork（TwhomeGH/oryx） | 上游（ossrs/oryx） |
| --- | --- | --- |
| 產品版本 | `v5.22.16`（5.22.x 線） | `v7.15.26`（7.x 線） |
| 共同祖先 | `da6040d3`，2026-08-11 | 同左 |
| 自共同祖先以來 | **537 個提交**、444 個檔案變動（+53,982 / −90,578） | **6 個提交**（版本、建置、註解維護） |
| 最近提交 | 2026-11-27 | 2026-11-18 |
| 目前狀態 | 活躍開發：轉播、診斷、API 文件、CI | 活躍維護：SRS 7、映像建置、註解整理 |
| 上游近期重點 | — | 升級建置鏈與 SRS 7（v7.15.25／v7.15.26）、修正映像啟動、移除 Live Room assistant |

**結論：不是「同一產品的兩個版本號」，兩者無法互換。** 版本號、映像標籤、安裝腳本、升級路徑、
UI 與平台 API 都已經不同。

> 早期文件曾寫「上游疑似停止維護」。**更精確的說法**：上游從 2024-11-16 到 2026-09-05 之間
> 沒有任何提交（約 22 個月），這段時間本 fork 持續開發；上游在 2026-09 起重啟維護，並把版本線
> 改為 7.x，但這波更新以建置鏈、SRS 7、映像啟動修正、版權年份與棄用為主，沒有新增功能。
> 因此「停止維護」在當時是事實，「現在已恢復少量維護」也是事實——兩者都寫清楚，避免誤導。

### 上游時間線（以 `git log upstream/main` 為準）

| 日期 | 上游動作 |
| --- | --- |
| 2024-11-16 | 最後一個實質提交（轉播支援以名稱選流） |
| 2024-11 → 2026-09 | **無提交**（本 fork 於此期間獨立開發） |
| 2026-09-05 | 更新 runner；AI 場景移至 Discouraged、移除 Live Room assistant（v5.15.24） |
| 2026-09-13 | 版權年份、Docker 建置鏈升級與 SRS 7（v7.15.25） |
| 2026-09-13 | 修正映像啟動、更新 checkout action（v7.15.26） |
| 2026-11-18 | 註解整理與稽核（Claude） |

這些提交合計 7 個（自 2026-08-11 共同祖先起算）；本 fork 同期為 537 個。

## 2. 不要把上游文件直接套用到本 fork

| 你會遇到的差異 | 說明 |
| --- | --- |
| 版本線 | 本 fork 5.22.x、上游 7.x；`platform/version.go`、映像標籤、`bump-version.ps1` 流程都不同 |
| 安裝／升級 | 上游 7.x 的安裝腳本與映像與本 fork 不相容；請照本 repo 的 `docs/deploy-guide.md`、`docs/version-and-upgrade.md` |
| 功能取捨 | 例如上游把 AI 場景與 Live Room assistant 移出／標為 discouraged；本 fork 保留但凍結（見 `TODO.md` 的 `[f]`） |
| 應用層 | UI、平台 API（`/terraform/v1/*`）、轉播、診斷、CI 都是本 fork 自行演化 |
| 共用的部分 | **SRS 核心**：本 fork 以映像輸入方式使用 `ossrs/srs:7`（Dockerfile 的 `ARG SRS_IMAGE`），核心仍來自上游 |

本 fork 對上游採**選擇性 cherry-pick**（`scripts/pick-pr.ps1`），不追隨主線；上游的教學與 FAQ
只在上游與本 fork 行為一致的部分適用，其餘以本 repo 的 `docs/` 為準。

## 3. 贊助管道明確區分

**這是本文件最想強調的一點：不要贊助錯地方。**

| 你想要的 | 該去哪裡 |
| --- | --- |
| 支持**本 fork**（TwhomeGH/oryx）的維護與功能開發 | **Twitch 頻道**：<https://www.twitch.tv/coffeelatte0709/about>（訂閱／打賞／bits） |
| 支持**SRS 本體與上游 Oryx** | 上游 [OpenCollective](https://opencollective.com/srs-server) |

> ⚠️ 贊助上游的 OpenCollective **不會**直接資助本 fork 的維護工作。
> 反之亦然：贊助本 fork 不會支持 SRS 核心或上游 Oryx 的開發。

### 為什麼要區分

- 上游的資源用在 SRS 核心與上游 Oryx（升級建置鏈、SRS 7、映像修正……）。
- 本 fork 的差異化功能（轉播 program bus、診斷系統、API 文件、CI 分流……）是本項目維護者
  獨立投入的時間，不會因為贊助上游而獲得資源。
- 若你同時使用 SRS 核心與本 fork，可以**分別**支持兩邊；這不是二選一。

## 4. 本 fork 相對上游的功能差異（可驗證）

以下功能在上游同期（6 個提交）中不存在，實作與文件都在本 repo：

| 領域 | 本 fork 的能力 | 文件 |
| --- | --- | --- |
| 多平台轉播 | program bus（`__forward_<app>_<stream>`）、hold／composite 備援、單一節目源編碼 | `docs/forward-program-bus.md` |
| 時間軸處理 | `normalizeMode`（auto／cfr／passthrough／off）、時間軸損壞修復、**來源時間軸重縮放**（偵測 1.29× 之類的時鐘偏差） | `docs/forward-program-bus.md` §9 |
| 診斷 | GPU、Redis/Valkey、磁碟、錄影、WebRTC、平台回呼、SRS 健康日誌、串流生命週期（含原因與受影響目標） | `docs/console-monitoring.md`、`docs/streams-query-api.md` |
| 轉播可觀測性 | 管線歷史、交付延遲趨勢、音畫同步量測、告警歷史（折疊＋已讀水位）、逐目標拒絕分類 | `docs/forward-program-bus.md` |
| 事後追查 | 場次紀錄（含節目源指令與來源參數）、時間軸側錄、原始來源留存（opt-in） | 同上 |
| API 文件 | 149 端點索引、OpenAPI 規格、自助瀏覽頁 `/players/api.html` | `docs/api-reference.md` |
| 語系 | 繁體中文（zh-TW，由 OpenCC 從 zh-CN 生成） | `docs/frontend-guide.md` |
| CI | 測試分片（依實測耗時平衡）、映像層快取、Node 24 actions、**映像需測試通過才發佈** | `docs/test-shards.md`、`docs/docker-usage.md` |

## 5. 其他支持方式（不花錢）

- 提 Issue／提 PR／參與討論。
- 在本項目 [GitHub](https://github.com/TwhomeGH/oryx) 給 Star。
- 翻譯或修正文檔、UI 文案。

## 6. GitHub 倉庫設定（維護者手動操作）

以下設定在 **GitHub 網頁**上，不是代碼：

- **About → Website**：目前指向原 SRS 官網（`ossrs.io`）。若希望首頁不誤導使用者，可留空或指向本 fork 的文檔。
- **About → Description**：建議明確寫出獨立維護與版本線，例如：

  ```log
  Oryx（原 SRS Stack）獨立維護分支：以 SRS 7 為核心，加入轉播 program bus／備援、完整診斷與 API 文件。
  版本線與上游 ossrs/oryx（7.x）不同，安裝與升級請以本倉庫 docs/ 為準。
  ```

  > 關鍵：**「獨立維護分支」與「版本線不同」必須寫出**，避免被當成官方 ossrs/oryx 或可直接互換。
- **Funding 按鈕**：由 `.github/FUNDING.yml` 自動產生，指向本 fork 的 Twitch 管道。
