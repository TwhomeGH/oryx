# Docs

本目录用于存放本项目新增的技术文档（Markdown），例如架构说明、部署指南、功能设计、修复记录等。

## 索引

- [部署指南](deploy-guide.md) — 部署入口：快速開始、埠對照、`/data` 目錄、環境變數，及部署相關文件一覽。
- [Fork 定位與贊助管道](fork-sponsorship.md) — 本 fork 與上游的關係、贊助該給誰（本 fork vs 原 SRS）、兩者的定位差異。
- [功能列表](features.md) — 已實現與規劃中的功能清單。
- [FAQ 與教學資源](faq-tutorials.md) — 常見問題與各類使用場景的教學連結。
- [PR 急救指南](pr-hygiene.md) — 分支改到亂七八糟時的重整手法（rebase -i/fixup/squash）＋通用交互工具 clean-commits.ps1。
- [硬體編碼（GPU 轉碼）配置指南](hardware-encoding.md) — compose 透通配置、組件頁卡片判讀表與排錯。
- [教學：如何撿起（Cherry-Pick）上游的 PR 並合併](cherry-pick-pr-guide.md) — 從上游 ossrs/oryx 挑選未合併的 PR，逐步套用到本 fork 的完整流程與衝突處理。
- [Docker 使用說明](docker-usage.md) — 本 fork 自有映像（GHCR）的部署、埠對照、版本發布與更新回退流程。
- [Docker 空間清理指南](docker-space-cleanup.md) — build cache / 映像 / vhdx 膨脹的診斷與清理，適合反覆 build Oryx 的開發機。
- [SRS 分離部署配置說明](srs-host-separation.md) — SRS_HOST / SRS_HTTP_STREAM_PORT 環境變數，把 SRS 拆出單獨機器跑的配置方法。
- [本地打包 Docker 映像](local-build.md) — 不等 CI，本機一條指令建置映像並套用到 compose 的流程。
- [測試分片與 CI 並行](test-shards.md) — 需要推流的測試如何自動分組並行、新增測試為何不必手動登記、以及自足性（shuffle）與環境前置的集中管理。
- [映像回退指南](rollback.md) — 新版出問題時，用 sha 標籤/舊版號/tar 快速退回正常狀態的操作手冊。
- [Forward 轉推功能架構](forward-architecture.md) — 轉推線的代碼地圖、FFmpeg 命令剖析、Redis 資料流與後續設計候選方向。
- [Redis 架構與 Key 設計](redis-architecture.md) — 後端 Redis 的 Key 總覽、結構慣例（CONFIG/TASK/global）、動態 map 設計與擴展準則。
- [Redis 5 升級 Valkey](valkey-migration.md) — 更新映像、沿用既有資料、確認服務正常及失敗復原；附建置與驗證紀錄。
- [推流診斷與 HLS 相容檢查](pushdiag.md) — FLV 分層診斷（來源端 SRS API／AVC 序列標頭異常 banner／fps 量測）、串流來源選單，及 Safari／行動裝置的 HLS 替代入口、播放限制與錯誤排查。
- [版本體系與升級指南](version-and-upgrade.md) — 產品版本 vs SRS 核心兩套版本號、SRS 主伺服器升級步驟、bump-version 一鍵工具。
- [自訂 SRS 核心替換](custom-srs-core.md) — 用手動建置或 VS Code Task 換成自己的 SRS 核心映像、能力與契約驗證、如何一鍵還原上游核心。
- [診斷工作階段](diagnostic-session.md) — 控制台一鍵同時跑長期／新連線兩個 reader，10 秒窗比較內容與交付速率；結果可檢視與下載。
- [音訊異常窗口監測（內容 vs 交付）](stream-audio-watch.md) — 10 秒窗、正常不落盤；分開內容速率與交付速率，避免把新連線追趕緩衝誤判成來源時間軸。
- [串流查詢 API：單流精確查詢](streams-query-api.md) — streams/query 支援 vhost/app/stream 參數，精確查詢單路串流狀態。
- [routers-console 監控：Redis / API tab](console-monitoring.md) — Redis INFO 監控與平台 HTTP 端點延遲分析：端點、資料語意、圖表與輪詢規則。
- [AI 服務擴展性指南](ai-model-config.md) — 接上本地 LLM（Ollama/LM Studio）或第三方 OpenAI 相容服務，自訂 ASR/聊天模型。
- [前端組件與頁面維護指南](frontend-guide.md) — 頁面骨架、排版慣例、i18n、能力探測卡片模式、Vite 特殊事項與常見炸點。
- [前端本地調試與測試指南](ui-debugging.md) — dev server 啟動、連真實後端、Playwright E2E、無後端調試、常見調試手法。
- [虛擬直播（vLive）前後端接口指南](vlive-frontend-api-guide.md) — vLive 後端接口一覽、`/secret` 的 update/delete 語義、前端新增/刪除平台的擴展方式。
- [播放器頁面排版與 CSS 修改指南](player-layout-guide.md) — player.css 架構、本地預覽模式、常見排版修改範例。
- [本地整合測試教學](local-test.md) — 在本機跑 CI 同款整合測試的完整流程、偵錯旗標與常見問題排解。
- [API 規格（OpenAPI）](../platform/containers/www/api/openapi.json) — 8 個維運端點的請求／回應 schema 與範例；執行中的實例在 `/openapi.json`，瀏覽介面 `/players/api.html`。
- [API 參考（自動產生）](api-reference.md) — 全部 `/terraform/v1` 端點索引：路徑、動作分支、認證方式、既有文件連結與實作位置；由程式掃描產生，CI 驗證是否過期。
- [Go 內部 API 怎麼查（go doc）](go-api-docs.md) — 為什麼沒有 pkgsite 站（`package main` 不產生符號文件）、`go doc` 的常用查法，以及 CI 的註解基線檢查。
- [API 認證架構與 Status Code 說明](api-auth-architecture.md) — middleware 認證流程、HTTP status code 對應邏輯、init/login 端點的無 auth 設計。
- [CodeQL 安全漏洞修復說明](security-fix-codeql.md) — 路徑穿越、反射型 XSS，以及移除 JSONP、固定回傳 JSON 的修正；含呼叫端遷移、部署、回歸測試與 CodeQL 待重掃狀態。
- [B 站教學影片資訊查詢：快取與風控應對](bilibili-tutorials-cache.md) — `/mgmt/bilibili` 的頻率問題（頁面載入一次 N 發）、風控 412 成因與多層應對（快取/singleflight/串行化）。
- [教程清單 manifest：位置與編輯指南](tutorials-manifest.md) — 教程清單放哪、怎麼加/改（免 rebuild）、擴展新平台來源與常見問題。
