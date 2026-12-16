# TODO

本專案的待辦與已完成事項。**單一入口**：計畫中的工作與已完成的工作都記在這裡，避免散落在 issue、對話或 commit 訊息裡。

- 目前版本：`v5.22.17`（`platform/version.go`）；尚無未發版提交
- 發版方式：`pwsh scripts/bump-version.ps1 -Release`（未給 `-Notes` 時自動以本批提交產生條目）
- 本地建置／部署：`pwsh scripts/tools/local-deploy.ps1 -Deploy`（見 [docs/local-build.md](docs/local-build.md)）

## 狀態標記

待辦一律用 GitHub 可辨識的任務清單：`- [ ]` 未完成、`- [x]` 完成。
需要更細的分類時，在標題前加括號註記：

| 註記 | 意義 |
| --- | --- |
| （進行中） | 部分完成，仍有明確缺口 |
| （凍結） | 存在但不投入，只修「影響建置或共用模組」的問題 |
| （已知限制） | 目前不改動，原因寫在該項說明 |

---

## 待辦

### 推流診斷頁（/players/pushdiag.html）

- [x] 圖表統一時間軸 — 四張圖改用「分析開始後的秒數」為共同 x 軸、共用 60 秒滑動視窗與秒制刻度；WebRTC 分頁的三張圖（RTT／位元率／jitter）也接上同一套時間基準（各自以 session 起點計時）；GOP 以平行時間陣列保存，統計與既有測試不受影響
- [x] 頁面拆檔 — 144KB → HTML 22.4KB＋`pushdiag.css`＋`js/pushdiag.js`(120KB)
- [x] 靜態資源版本化 — HTML no-cache ＋ 資源網址帶 `?v=<建置 revision>`（CI 傳 github.sha、本機傳 git HEAD、未帶參數則 `dev-<timestamp>`）；css/js 維持 30 天快取，換 build 即失效，附守門測試
- [x] 轉播整合測試偶發失敗 — 原因是來源只推 9 秒、而冷啟動綁定可能更久，來源先消失導致 target 永遠到不了 live；改為來源存活至測試主動 stop，並先確認綁到本測試的 stream
- [x] 診斷頁深層連結 — 支援 `?app=&stream=[&autostart=1]`：預填並切到手動輸入（避免被「跟隨來源」覆蓋）；開始分析後把來源寫回網址，方便分享
- [x] DTS 倒退時間軸標記 — 影片 DTS 倒退與音訊 PTS 回退各以標記畫在封包圖的共用時間軸上（頂端三角／菱形），不再只有累計次數
- [x] 音訊時鐘漂移歷史 — 新增「音訊時鐘漂移 (ppm，近 30 秒)」圖，每 5 秒取樣、共用同一時間軸；樣本不足時不給值
- [x] 圖表保留與可讀性 — 序列改為**以時間保留**（封包／取樣 180 秒、DTS／GOP 300 秒），修掉「只畫最新十幾秒就換掉舊資料」；偏移圖固定 ±100ms、綠帶 ±50ms、零線，ppm 圖固定 ±1000ppm、綠帶 ±500，GOP 以自身中位數 ±20% 為綠帶；每張圖標題加即時數值（中位／最大／p10–p90）

### 轉播（forward）

- [x] 交付延遲趨勢圖 — 取樣改由 supervisor goroutine 每 5 秒記錄（延遲要同時比對節目源與 fanout 的媒體時間，只看 fanout 的 progress 算不出來）；管線歷史新增「交付延遲（節目源→各目標）」列，固定 0–3 秒刻度、0–2 秒綠帶，未量到時整列不顯示
- [x] 轉播告警（歷史為主） — Redis `SRS_FORWARD_ALERTS` 保留 500 筆，同目標同類型 5 分鐘內折疊；未讀以水位線計算；涵蓋 source-outage／source-recovered／degraded／offline-stop／end-stop／program-stall／program-fallback／av-desync；診斷頁「轉播告警」卡片可標為已讀並選擇性開啟桌面通知
- [ ] 告警 Webhook（選配） — 目前只有站內歷史＋桌面通知；要接 Discord／Slack 需新增獨立的「告警 Webhook」欄位（不與 SRS callback 混用）
- [x] 節目源音畫同步量測 — 對節目源維持一條長生命週期 ffprobe，每 30 秒結算「時鐘分歧（ms/分）」與「交貨偏移（ms）」；分歧 >100ms/分（≥2 樣本）或偏移 >200ms 發 `av-desync`；介面未滿 2 樣本前顯示「取樣中」
- [x] 目標健康度細分 — 解析 fanout stderr 歸類平台端拒絕（auth／handshake／dns／timeout／connect／rejected）並計數；`auth`／`handshake` 首見即發 `platform-reject` 告警；precheck 失敗也歸類
- [x] 來源時間軸偏快偵測 — `timelineRate` >1.05 持續 90 秒 → `source-timeline-fast` 事件＋warning 告警；媒體時鐘 >1.05× 時不採用被扭曲的速率探測（修掉無故重建節目源）
- [x] 來源時間軸重縮放 — `auto`（預設）／`off`（僅告警）／`manual`（固定倍率）；節目源輸入加 `-itsscale`，只改時間戳、仍 `-c copy`；實測值做 EMA、偏離 >10% 才重新發佈；詳情頁顯示「生效中／監測中／關閉」
- [x] 測試目標自動收尾 — TEST 目標重啟後不自動啟動、來源離線 2 分鐘自動停用，轉播頁紅框列出並可一鍵停用／忽略 30 分鐘
- [x] 場次紀錄補齊（O3） — `actions=sessions` 增加節目源指令、節目源日誌、時間軸計畫與來源探測（解析度／fps／CFR／jitter／音訊 kbps＋取樣率）
- [x] 原始來源留存（O5） — 設定可開「保留原始來源」，`-c copy` 錄到 `/data/forward-origin/`，保留 2 場、剩餘 <5GiB 自動跳過，`action=origin` 可列出
- [ ] 每個目標獨立的結束畫面 — 目前結束畫面掛在共享節目源，任何目標結束都會讓所有目標看到同一段文字；真正做到「每目標不同」需放棄共用節目源（成本 ×N），屬架構取捨
- [ ] 管線歷史延長保留 — Valkey 只保留 1 小時（720 筆 × 5s）；更長需寫 JSONL 或外部 TSDB
- [x] 來源綁定可見化 — 「影片源」改為下拉（自動／活躍清單／手動預先綁定），排除各目標輸出與 `__forward_*`；狀態顯示 `boundSource`、`sourceMode`（auto／pinned）、`boundAt`，指定但未推流時顯示「等待來源上線」
- [x] 備援歸屬改為來源 — `failover = SRS_FORWARD_SOURCE_CONF[app/stream] > 全域預設 > hold`；每目標欄位不再讀取；模式變更會重建節目源並記錄 `failover-change`；狀態新增 `failoverLevel`（source／global／default）
- [x] 節目源停滯看門狗對「稀疏來源」誤判 — 1.9fps／1.5 秒間距的合成來源在啟動後 10 秒內被判停滯兩次並自動切 composite（program-fallback），使 copy 計畫幾乎不會存活；需以實測 advance 間隔調整門檻或改用來源 frames 計數，避免把健康的低幀率來源當成停滯
- [ ] 每來源覆寫的編輯器 — 目前每來源覆寫只有 API（`forward/source`）；多來源時需要「僅此來源」的介面（單一來源已由設定頁正確處理）
- [ ] （已知限制）結束直播的重建空窗 — 換字必須重建節目源，結束瞬間下游約 5 秒空窗；這是本鏡像 ffmpeg 沒有可用的執行期改字通道所致
- [ ] （已知限制）slate 與 hold 的取捨 — `hold` 零空窗但凍結畫面；`slate` 有 2–5 秒換手空窗。見 [docs/forward-program-bus.md](docs/forward-program-bus.md)
- [ ] 評估單一目標時略過節目源 — 目前每個目標都經節目源轉一手（copy 模式實測約 0.4% CPU／43MB），換取來源中斷時下游不受影響
- [x] 結束直播顯示結束文字 — 結束文字改畫在 overlay 之後的頂層，來源還活著也看得到；composite 以重建節目源換字（zmq 在本鏡像不可用），hold 無法渲染故立即停止；寬限預設 60s→30s 並一次性遷移
- [x] 節目源遮蔽下游監測的補償 — 狀態新增 `fallbackSeconds`／`offlineStopMinutes`；navbar 徽章顯示「來源中斷 Ns」與說明；事件時間線記錄 `source-outage` 與 `source-back`（實測中斷 11s）。取樣必須放在隨 run 啟動的 supervisor goroutine，因為 `doForward` 會阻塞整個 run，寫在迴圈邊界在執行中不會跑到
- [x] 漂移語意拆解 — 時間軸速率（media 秒／牆上秒，1.000 健康）與每小時偏移，另保留「領先實際時間」並註明不是延遲；需 30 秒取樣才給值
- [x] 節目源轉碼指標 — 解析 publisher 的 `-progress`：fps、實際輸出幀率、speed、碼率、首格耗時，補上先前完全看不到的合成管道成本
- [x] 節目源時間軸計畫可見 — 顯示 copy／repair／cfr／composite 與原因代碼，並揭露來源 CFR/VFR 判定
- [x] 輸出幀率可選 — 只影響會重新編碼的路徑（備援畫面、強制 CFR）；跟隨來源或固定 23.976–120／自訂，高於來源會夾回
- [x] CFR/VFR 判定改實測 — 取樣 3 秒幀間隔判定，不再信任 `r_frame_rate`／`avg_frame_rate`；介面附抖動或最大間隔作為依據
- [x] 備援模式的節奏代價提示 — 選 `slate` 時當場說明會固定幀率重新編碼、VFR 會變 CFR

### 診斷與監控

- [ ] 磁碟 I/O 壓力 — cgroup `io.stat` 可取得，屬第二線指標
- [ ] Redis 慢查詢面板 — 已有 SLOWLOG 摘要，尚未逐筆展開
- [x] WebRTC 連線診斷 — 診斷頁卡片顯示啟用狀態、RTC UDP 埠、ICE candidate、來源位址、`rtmp_to_rtc`／`rtc_to_rtmp` 與 `rtc-play` session；容器內自動偵測到的 Docker 位址（172.18.0.2）會被標出
- [ ] `streams/fps` 探測結果持久化 — 目前只在前端保存，重整頁面即失去上一筆成功值與失敗時間
- [x] 平台回呼（callback）驗證診斷 — 記錄每次回呼的時間／action／stream／目標（scheme+host）、HTTP 狀態、延遲、結果（ok／http-error／code-error／send-error）與最近 50 筆；診斷頁可一鍵送測試事件
- [ ] （已知限制）WSL GPU 編碼器利用率 — WSL 不回報 `utilization.encoder`，介面已標註 0% 代表未知
- [ ] （已知限制）錄影必須開啟 HLS — 錄影由 SRS `on_hls` 分段驅動；HLS 關閉時不會產生任何檔案，診斷卡會明示
- [ ] （已知限制）錄影收尾有延遲 — worker 在最後分段後仍保留 30s（正式 300s）才收尾，期間顯示「等待收尾」屬正常
- [x] SRS 健康計數（publish timeout／kickoff／queue overflow） — SRS 改寫檔案日誌 `/data/logs/srs.log` 並鏡射到 stdout（docker logs 不變）；診斷卡掃描最近 256KB，統計錯誤樣式與四類關鍵失敗
- [x] SRS 檔案日誌輪替 — 實測 SRS **不會**自行輪替（預塞 31MB 後重啟仍繼續 append，fd 為 O_RDWR|O_APPEND）；改由平台在查詢前與每 10 分鐘檢查，超過 16MB 保留最新 4MB 截斷，實測 31MB → 4MB
- [x] 串流生命週期「事件→原因→影響」 — 發布者 IP／client、session 時長、受影響的轉播目標、平台踢除原因；播放事件分開存放
- [x] 影片流無資料／無影格警示 — `video_frames` 與 `recv_bytes` 雙軌判定，區分「有資料沒畫面」與「完全沒資料」
- [x] 影片流每流詳情 — 發布者、累計影格／流量、來源 tcUrl（遮蔽 secret）、消費者清單
- [x] 錄影（DVR）狀態卡 — 錄影中／等待收尾／疑似中斷／已完成／檔案不存在，含分段數、大小、時長
- [x] 幀率探測失敗回報 — 改為 200 + reason（timeout/no-frames/failed），介面顯示原因並保留舊值標記
- [x] 轉播執行紀錄持久化 — 最近 10 場寫入 `SRS_FORWARD_SESSIONS:<platform>`
- [x] 時間軸側錄失敗可見 — meta 記錄錯誤碼與細節，查詢時推導 done／open／stale／failed，介面以警示色顯示「擷取失敗（未取得封包）」與「未收尾」

### SRS 核心替換與升級（評估）

兩條路線分開追蹤，不混在同一次升級：

- [x] **自訂 SRS 核心替換入口** — `docs/custom-srs-core.md` 與 README／docs 索引；VS Code Task「SRS core: deploy custom image」「SRS core: revert to upstream」；`local-deploy.ps1 -UpstreamSrs` 清除已記住的自訂核心並還原 `oryx:local`＋`ossrs/srs:7`

- [x] **SRS 8.0-d4 行為實驗（第一～三輪）** — 以隔離容器 `oryx:local-srs8`（`ossrs/srs:v8.0-d4` → 回報 `srsVersion=8.0.82`、`srsSource=local`）實測：`srs-contract.sh` **19/19 PASS**；forward 整合測試 Platform／Keepalive／Slate 全 PASS；`PublishRtmpRecordMp4` PASS；`CallbackOnPublishSuccess`／`CallbackOnPublishFailed` PASS（callback 測試需容器內外埠號相同，使用 `-p 2022:2022`）；媒體測試 `PublishRtmpPlayFlv_SecretQuery`／`SecretStream`、`PublishRtmpPlayHls_SecretQuery`／`NoHlsCtx`／`WithHlsCtx`、`PublishSrtPlayFlv_SecretQuery` 全部 PASS。第三輪 A/B：相同 720p30 1.5Mbps 合成推流下，兩者 CPU／記憶體用量接近（各 6 次取樣約 2–6.5%／24–30MiB，含平台容器總量）；SRS8 `/api/v1/streams` 多出 `streams[].alive` 欄位，其餘欄位與 `/api/v1/clients` 相同。第四輪：on_publish callback 拒絕時兩者 ffmpeg 皆以 -5／I/O error 結束，客戶端結果相同；late-join HTTP-FLV 兩者都在首包就送 video_seq／audio_seq／keyframe，未缺 sequence header，三次量測 SRS7 約 31–34ms、SRS8 約 5–6ms（差異小且在隔離容器量測，仍待更多樣本）。尚未比較 WebRTC 實際媒體與推流診斷數值差異
- [ ] **上游 SRS 8.0 評估（外部控制）** — 目前 `7.0.218` 已是 7.x 最新（`v7.0-b0`），不直接在正式 release 升 8.0 dev；後續由上游決定修正節奏，我們只追蹤 8.0 穩定版與與 Oryx 相依的修正（hooks、HTTP-FLV late-join、DVR、RAW reload、`on_play`/`on_publish` 拒絕回報），必要時以 `SRS_IMAGE=ossrs/srs:v8.0-d4` 建 `oryx:local-srs`，在隔離容器跑 `srs-contract.sh` 與三個 forward 整合測試，確認契約與行為後才評估列入 release
- [ ] **自控核心 `F:\srs`（TwhomeGH/srs-win）Linux 部分驗證** — 以 SRS `v7.0.89` 為基礎的 Windows 原生移植，有 `linux-build.yml` 與 Linux 建置部分，但 Linux 端尚未驗證能產出與 `ossrs/srs:7` 相同的映像契約；需先在隔離容器建置、執行 `srs-contract.sh` 與 forward 整合測試，確認前不進正式映像。此線由我們控制修正與 cherry-pick，需另外決定長期維護流程（同步上游、映像發佈、回滾）

### 設定頁

- [ ] （進行中）SRS 選項重新分組 — 已把 GPU 從磁碟獨立；其餘（HLS／延遲／流管理）仍待整理
- [x] GPU 獨立分頁 — 設定 → GPU

### 工具與 CI

- [ ] 品質比對自動對齊 — 目前仍需手動掃描偏移；循環來源會讓自動搜尋失準
- [x] PowerShell 說明文件檢查 — `scripts/tools/check-ps1-docs.ps1`，PR 時執行
- [x] CI 失敗分類標註 — Go／整合測試失敗會輸出 `::error` 註解與 Job Summary
- [x] API 參考產生器 — `scripts/tools/gen-api-reference.py` 掃描 handler 註冊點，產生 `docs/api-reference.md`（148 端點：動作、認證、既有文件連結、實作位置）；PR CI 以 `--check` 驗證是否過期
- [x] Go 內部 API 文件（L0） — `docs/go-api-docs.md` 說明為何沒有 pkgsite 站（`package main` 不產生符號文件，issue #65731）與 `go doc` 查法；新增 `scripts/tools/godoccheck.go` 以每檔基線做棘輪（新增無註解匯出符號即 CI 失敗，目前 25 檔／322 個），掛進 `check-api-reference` job
- [x] OpenAPI 規格與瀏覽頁 — `scripts/tools/gen-openapi.py` 以真實回應推導 8 個維運端點的 schema（forward／streams／record／disk／GPU／SRS 健康／版本），輸出 `platform/containers/www/api/openapi.json`，執行中實例在 `/openapi.json`；`/players/api.html` 提供搜尋、欄位表、範例與 curl；CI 驗證規格與程式一致

---

## 凍結（存在但不投入）

這些是上游 Oryx 的示範場景。它們不是壞掉，而是**從來沒有被我們的實際用法驅動過**：最後一次功能改動停在 2026-08-29（AI 後端）與更早的 UI，之後只有全域重構的機械替換掃到（例如 2026-11-08 的斷線提示改動）。

界線：**只修「會讓建置失敗或影響共用模組」的問題**（lint、路由、i18n、共用 hook）；不新增功能、不補診斷、不因使用者回報的單點問題擴大投入。

- [ ] （凍結）vLive（虛擬直播） — 把本地影片 loop 成 RTMP；OBS 的媒體源已直接取代，且真正的需求（多平台轉播）由 forward 承擔
- [ ] （凍結）直播間（Live Room） — 載體是「標題＋串流金鑰」，價值全在內嵌 AI 助播（Whisper＋LLM＋TTS）；AI 未設定時只剩空殼。若要重做，應是「可分享的觀看頁＋觀眾統計」，不是 AI 外殼（見下方決策）
- [ ] （凍結）轉碼（Transcode） — 把 ffmpeg 指令包成 UI；forward 的 normalize／encode 參數已覆蓋實際用途
- [ ] （凍結）AI 字幕（Transcript） — 依賴 OpenAI Whisper ASR，需 API key 且按量計費；沒有 key 就是不可用
- [ ] （凍結）配音（Dubbing） — 依賴 OpenAI TTS，同上
- [ ] （凍結）OCR — 依賴外部視覺 API，同上

### 待決：直播間是否重做

- [ ] 若要做，方向是**「分享觀看頁」**：每個串流一組可分享網址＋QR、即時觀眾數、開播狀態、錄影連結，資料來源用既有的 SRS `/api/v1/clients` 與串流生命週期事件；**不接 AI**
- [ ] 若不做，維持凍結，並在場景頁標註「示範場景」

---

## 已完成

### 最近（v5.22.x）

| 版本 | 內容 |
| --- | --- |
| v5.22.16 | 來源時間軸偏快偵測與重縮放（auto/off/manual）、測試目標自動收尾與頁面告警、場次紀錄補齊節目源指令與來源參數（O3）、原始來源留存（O5）、拒絕分類建置橫幅誤判修正、稀疏來源首格延遲修正 |
| v5.22.15 | 轉播可靠性與可觀測性：節目源停滯保命、場次紀錄與 `tzdata`、告警歷史、交付延遲趨勢、節目源音畫同步量測、平台端拒絕分類、pushdiag 圖表保留 |
| unreleased | 來源綁定可見化（`052dd1f`）、備援歸屬改為來源＋變更即重建（`68956c80`） |
| unreleased | **轉播穩定性**：看門狗改判「媒體時間前進」（舊版看 progress 區塊永不觸發）、連續停滯改發備援畫面續播、輸出幀率改以實測（`r_frame_rate` 曾把 60fps 讀成 120fps）、場次紀錄改 supervisor + `WithoutCancel`、側錄失敗可見、`tzdata` 讓日誌時間＝本地時間（`61cd9e9`、`78176cb`、`d272f8f`） |
| unreleased | 轉播告警歷史＋桌面通知、交付延遲趨勢圖、節目源音畫同步量測（`448062e`、`3221835`、`6a96c15`） |
| unreleased | pushdiag 圖表保留與可讀性（時基保留、健康帶、即時數值）（`fb52960`）；Go 內部 API 文件 L0＋註解棘輪（`4a5f9c4`） |
| unreleased | `/players`、`/tools` 的 HTML 改為 `no-cache`；導覽列推流診斷連結加快取破壞參數（`ed0ec7b`） |
| unreleased | 推流診斷：GOP 分布統計 p50/p90/p99 + 分桶（`10e7393`） |
| unreleased | 推流診斷：連線摘要列、畫面落後、時鐘漂移 ppm（`c4da62f`） |
| v5.22.8 | **修正錄影完全無法運作**（DVR 路徑相對 cwd，on_hls 全 500）；串流生命週期原因/影響、影片流無資料/無影格警示與每流詳情、錄影狀態卡、幀率探測失敗回報、位元率單位修正 |
| v5.22.7 | 轉播時間軸策略 `normalizeMode`（預設保留 VFR）、時間戳損壞改為重建時間軸、來源原始 PTS/DTS 留存 |
| v5.22.2 | 轉播執行紀錄持久化、診斷日誌擴充（PTS/DTS 樣式）、管線歷史只反映本次執行 |
| v5.22.1 | GPU 診斷擴充（編碼器／解碼器／溫度／功耗）、WSL 提示、GPU 獨立分頁、啟動清空幽靈流 |
| v5.22.0 | 管線歷史圖表、結束直播立即停止、來源時間戳跳躍自動重啟、測試工具安全防護 |
| v5.21.x | 控制台轉播頁、GPU／磁碟／Redis／生命週期診斷、zh-TW 語系、前端離線提示 |

### 更早

| 主題 | 內容 |
| --- | --- |
| 轉播架構 | 節目源（program bus）+ slate/hold 備援；下游只讀節目源，來源中斷不影響已建立連線 |
| 轉碼 | GPU 編碼器選擇（NVENC → AMF → QSV → libx264）、CFR 正規化、GOP 依 keyframeSeconds × fps、音訊沿用來源碼率／取樣率 |
| 測試工具 | `forward-quick-test.ps1`、`forward-latency.ps1`、`forward-quality-compare.ps1`、`forward-drift.ps1`、`gpu-who.ps1` |
| SRS 設定 | 延遲模式（compat／low）、HLS 總開關、磁碟容量診斷 |
| CI | `paths-ignore`、concurrency、quiet gate、Go 測試註解、`actions/cache@v5` |

---

## 已知限制（暫不改動）

| 限制 | 原因 |
| --- | --- |
| SRS 原生 forward 無法改寫 app／stream key | 因此必須保留 Go + FFmpeg 轉推 |
| 同一個 stream 只能有一個發布者 | 換手必然短暫中斷，無法零空窗切換到 slate |
| 孤兒流清理器停用 | SRS `/api/v1/streams` 回報不完整，掃描會誤刪活躍流；改為啟動時清空 + 刪除目標時踢除 |
| 轉播指標解析自 FFmpeg progress 行 | 非直接探測輸出，屬近似值 |
| 交貨偏移不是唇音同步值 | 只對齊到一個音訊封包（AAC 約 21ms），固定內容偏移量不到；真正的訊號是「時鐘分歧」，唇音同步需解碼兩軌做內容相關 |
| 桌面通知只在頁面開著時有效 | 瀏覽器 Notification 的生命週期綁在頁面；因此告警以站內歷史為主體，通知只是提示 |
| 音畫量測需要 2 分鐘基線 | 第一個樣本若只用 1 分鐘，量化誤差會到 ±40ms/分，因此未滿 2 分鐘不寫入樣本 |
