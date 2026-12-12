# 推流診斷與 HLS 相容檢查

`platform/containers/www/players/pushdiag.html` 以 FLV 原始封包診斷為主，另提供 WebRTC 分析及 HLS 畫面檢查。FLV 預覽不支援或解碼失敗時，停用的只有預覽，頁面保留「僅分析 FLV 封包」，繼續透過 Fetch 讀取原始 FLV，解析時間戳、GOP 與封包資訊。只有無法讀取 FLV 串流或 RTC 失敗時才提示 HLS 替代入口，也可手動選取 HLS 頁籤；切換 HLS 會停止 FLV 分析。

預覽庫由 mpegts.js 1.7.3 升至 1.8.2，使用 `getFeatureList().mseLivePlayback` 判斷直播能力，並設定 `disableRemotePlayback` 以滿足 Safari ManagedMediaSource 的使用條件。1.8.0 起支援 iOS 17.1+ 的 ManagedMediaSource；1.8.1 還修正較新 Safari 的能力偵測。詳見 [mpegts.js 版本說明](https://github.com/xqq/mpegts.js/releases)、[WebKit 條件說明](https://webkit.org/blog/14735/webkit-features-in-safari-17-1/)。

FLV 封包解析不依賴 MSE／ManagedMediaSource 或影片解碼器；但仍需要 Fetch 串流讀取能力、可存取的 HTTP-FLV 端點及正確的 CORS。缺少這些條件時，換成 flv.js 也不能保證解決，HLS 更不能提供原始 FLV 封包診斷。

## Safari／行動裝置

1. 選取「HLS 相容檢查」，或在錯誤提示中按「改用 HLS 檢查」。切換時會停止原本的分析及播放器。
2. 確認 HLS 網址。標準 `.flv` 路徑會換成 `.m3u8`；標準 WHEP 網址以 app／stream 推導路徑，保留其他查詢參數。不同的 HLS 主機、埠或自訂路由必須手動修正。
3. 按「開始 HLS 檢查」。優先使用瀏覽器原生 HLS，其次使用 HLS.js。預設靜音與行內播放；若自動播放被阻擋，依提示點影片的播放按鈕，可在播放器開啟聲音。

HLS 可檢查畫面、解析度及緩衝秒數，延遲通常較高，不能提供 FLV 封包／GOP 或 WebRTC RTT／丟包統計。伺服器必須啟用 HLS 且串流在線；fallback 不會自動替伺服器轉碼或開啟 HLS。

若載入失敗，確認 `.m3u8` 與分片皆可存取、認證、CORS、TLS 憑證及影音編碼。HTTPS 頁面不能使用 HTTP 串流。無原生 HLS 的環境還需要成功載入 CDN 的 HLS.js。等待超過 20 秒會停止並提示重試。

## 分層診斷（2026-09 新增）

FLV 分析頁新增「分層診斷」卡片，與「即時預覽」並排（`.diag-grid.cols-3-2`，桌機 3:2；左欄＝即時預覽＋連線統計，右欄＝分層診斷＋健康診斷），方便一邊看畫面一邊看診斷；窄版（≤1000px）自動堆疊。卡片把整條 RTMP/FLV 資料路徑拆成數層，每層以「預期 → 實際」呈現，狀態徽章（正常／注意／異常／待測）一眼看出哪一層異常：

| 層 | 預期 | 實際來源 |
| --- | --- | --- |
| 來源端 (SRS API) | `publish active`，FLV 實測 ≈ `recv_30s` | SRS `/api/v1/streams/`：publish/clients/recv_30s/send_30s/video/audio |
| HTTP-FLV 連線 | HTTP 200 + `video/x-flv` | Fetch 狀態、Content-Type、接收緩衝 |
| FLV 容器 | 簽章 FLV、version 1、hasVideo=1 | 解析 FLV header |
| AVC 序列標頭 (SPS/PPS) | 首個 video tag 為 `avcPacketType=0`，含有效 SPS+PPS | 解析 AVCDecoderConfigurationRecord |
| 視訊時間戳 (DTS) | 單調遞增，fps ≈ VUI | 近 3 秒幀率／jitter／間距 |
| AAC 序列標頭 (ASC) | 首個 audio tag 為 `aacPacketType=0` | 解析 AudioSpecificConfig |
| 影音同步 | \|offset\| < 1000ms，無持續漂移 | `syncSeries` 樣本 |

來源端層把 SRS 的 `recv_30s`（推流端進來的碼率）與頁面 FLV 實測碼率並列；若 FLV 實測 < `recv × 0.8`，標「注意」並提示交付層可能掉包。這可用來分辨問題在 encoder／來源，還是在交付（Go proxy、consumer queue、瀏覽器）。HTTP-FLV 連線層也會顯示未消化的接收緩衝；緩衝持續變大代表解析落後，可能造成伺服器 consumer queue 溢出丟 GOP。

### AVC sequence header 異常醒目提示

當 AVC sequence header 缺失、結構錯誤或 SPS 解析失敗時，頁面頂端會出現紅色 banner，逐欄列出「預期 → 實際」：`configurationVersion`、`lengthSizeMinusOne`、`numOfSequenceParameterSets`、SPS/PPS 長度與截斷、首個 video tag 型別、IDR 是否早於 sequence header。若異常已恢復（例如後續收到有效 header），banner 改為藍色資訊提示並保留異常次數。

### fps 量測

- 只有實際影格（`avcPacketType=1`）計入 `videoTsHistory`，AVC sequence header 不再被當成一幀（先前會灌水）。
- 「分層診斷」與健康診斷使用**近 3 秒**視窗（`recentFpsStats`，回傳 fps／jitter／間距）；另有 `measureFps` 為整個 600 幀窗的平均，兩者並列可看出來源是否在變動。判斷「波動」時以 SPS 的 VUI fps 為預期值對比。

## 串流來源選單（2026-09 新增）

「連線設定」最上方有兩個下拉：

- **分析來源**：`跟隨來源（釘選目前這一路）`／每個活躍流 `app/stream`／`手動輸入`。
- **預覽來源**：`跟隨分析串流`／另一路活躍流；分析進行中切換會即時重啟預覽。

資料來自 SRS `/api/v1/streams/`（與 console 相同來源），每 5 秒、且只在頁面可見時更新。認證沿用同源 `localStorage.SRS_TERRAFORM_TOKEN` 的 bearer；未登入或 API 失敗時退回手動輸入，並在提示列說明。「跟隨」採**釘選**語意：選定後固定跟著該 `app/stream`，即使它暫時離線也不自動跳走。

FLV URL 由 `host + '/' + app + '/' + stream + '.flv'` 組成（不再硬編 `live`，新增 `app` 輸入）。頁面預設主機為**目前開啟頁面的 origin**（`window.location.origin`），避免遠端開啟時誤連 `localhost` 而誤判「不支援 HTTP-FLV」；只有以 `file://` 直接開啟時才回退 `http://localhost:882`。

## WebRTC 掉幀量測（2026-09 修正）

WebRTC 分析的「掉幀率」來自 `inbound-rtp` 的 `framesDecoded` / `framesDropped`。`framesDropped` 是**解碼前**被丟棄的幀（不完整／太晚，通常源於封包遺失或延遲），不是 CPU 解不動。

先前的算法用**每次 getStats 間隔（250ms）的差值**當「近期掉幀」，樣本太小：30fps 下一個窗只有約 7 幀，掉 1 幀就是 14%，容易誤報（曾出現 60%）。現改為：

- **近期**：以 3 秒滾動窗計算（`computeFrameDropRates`，取「至少 3 秒前的最新樣本」為基準），窗未滿 1.5 秒前不顯示，避免早期小樣本。
- **累積**：自開台至今的 `framesDropped / (framesDecoded + framesDropped)`，作為對照。

表格欄位改為「掉幀率(近3s/累積)」，健康旗標也同時顯示近期與累積。另修掉 `v` 缺失時把基準歸零、導致拿累積值當近期值的 bug（改為只在有 `v` 時取樣）。

## 修正與驗證

GOP 以收到的 FLV 關鍵影格 DTS 差值計算，AVC sequence header／end tag 不計入關鍵影格。**邊界起點對邊界起點**：若同一個邊界連續出現多個關鍵影格（2026-11-29 實測為每個 2 秒邊界 3 個 IDR，間隔 16–17 ms），這些連續影格會合併成一個邊界，另以「關鍵影格群組 N 幀／邊界」顯示；不會因為取所有間隔的中位數而誤報成 0.02 秒 GOP。健康提示顯示最近最多 200 個有效間隔的最大值，不代表最新一次；影片資訊另列中位數、最近一次及最大值。5 秒為目前警告門檻，不代表符合推流端設定的 2 秒目標。連續關鍵影格會讓每個邊界多花數倍位元（每個 IDR 都是完整影格），若持續出現應檢查推流端的關鍵影格設定。

怎麼讀「關鍵影格群組」：

| 數值 | 意義 |
| --- | --- |
| `1 幀／邊界` | 標準行為：每個 GOP 邊界一個 IDR |
| `2 幀／邊界`（每個邊界都出現） | 推流端在同一個邊界送出了兩個完整 IDR（實測 2026-11-29 間隔 16–17ms、各 60–90 KB），位元約加倍在關鍵影格上 |
| 多幀且偶爾出現 | 畫面劇烈切換造成的額外關鍵影格，屬正常 |
| 多幀且每個邊界固定出現 | 推流端有兩個週期性關鍵影格觸發（例如編碼器 GOP 計時器加上 App 自己的 requestKeyFrame），不是 Oryx 產生 |

判斷方式：GOP 中位數正常（例如 2.00s）但群組固定大於 1，表示「節奏正確、每個邊界打太多次」，問題在推流端編碼設定，不在平台或轉播管線。「已收到影音封包」僅表示觀察到影音 tag，不保證播放、同步與 GOP 全部正常。

2026-10-15 區網串流抽樣：解碼後的連續關鍵影格間隔為 2.474、2.454、2.472、2.474、2.456、2.436 秒，未重現畫面曾顯示的 5.9 秒。這只能說明採樣期間的行為，不能排除先前停頓、丟幀或診斷接收端落後。

## 音訊串流的判讀

「音訊串流」層的預期值是 `取樣率/1024`（48kHz AAC-LC → 46.875 影格/秒），但只看平均值不足以判斷健康，因此同一層另外列出：

| 指標 | 計算方式 | 能回答 |
| --- | --- | --- |
| 幀率偏差 | 最近 3 秒媒體時間的實測率 ÷ 目標率 − 1，超出 ±10% 才警告 | 有沒有掉幀，或 tag 重複 |
| 間隔分佈 | 同一窗口的間隔中位數、p95、最大值；大於 1.5× 影格時長記為一次 gap，大於 500ms 另計 | 平均正常但中間有洞（斷音） |
| 碼率區間 | 最近 5 秒（不足 5 秒以實際秒數計）每秒音訊位元的 min–max 與標準差 | 「碼率穩定」到底穩不穩 |
| PTS 分類 | 見下表 | 時間戳異常是哪一種 |

PTS 分類（2026-12-10 修正，先前任何一次 `ts <= 前一筆` 都計為「回退」且永久累計）：

| 分類 | 條件 | 是否警告 |
| --- | --- | --- |
| 時間戳重置（重連） | 差值 ≤ −1000ms | 否，另列次數 |
| 毫秒量化／重複 tag | −2ms < 差值 ≤ 0 | 否，另列次數 |
| PTS 亂序 | −1000ms < 差值 ≤ −2ms | 是，顯示次數與最近一次的幅度 |

另外兩個修正：ASC（AAC 序列標頭）不再參與時間戳比較（它的時間戳沒有意義，重推時的 `ts=0` 曾因此被算成回退）；重複 tag 不再讓實測幀率被高估（舊算法用 `(筆數-1) ÷ 正間隔總和`，重複的那一筆讓分子多 1）。

「音訊資訊」卡片（不需要展開分層診斷）現在直接列出：AOT、取樣率、頻道、每影格樣本與影格時長、量測幀率與偏差、位元率（近 5 秒區間與 σ）、間隔中位/p95/最大、>1.5× 影格與 >500ms 次數、近 5 秒無音訊秒數、PTS 亂序／重連／重複次數、目前 PTS。判讀方式：

| 症狀（卡片上） | 意義 |
| --- | --- |
| 量測幀率明顯低於目標（例如 42.0 / 46.9，−10.4%） | 音訊影格真的少了，約等於每秒丟 4–5 幀 |
| `間隔異常 >1.5× 影格 N 次`、p95/最大變大 | 遺失造成時間軸出現洞，N 次就是洞的數量 |
| `無音訊秒數` 大於 0 | 有一段完全沒有音訊 tag，通常就是聽到的斷音 |
| 位元率區間含 0 或 σ 很大 | 同上，空洞把平均值拉低、離散變大 |
| PTS 亂序 > 0 且有幅度 | 時間戳真的倒退，`-c copy` 無法修復 |

健康與否要用整組數字判斷：單看平均碼率會把「每秒掉 5 幀、但每幀變大」誤判成正常。

移除原本以原生 HLS 能力判斷後直接把 `.flv` 交給 video 的錯誤分支。FLV／RTC 播放 Promise 錯誤會被處理，RTC 失敗會關閉連線並恢復操作按鈕。HLS 停止、切換與失敗會清除播放器及逾時計時器。

`ui/src/pages/PushDiag.test.js` 的 12 項測試涵蓋網址轉換、原生 HLS 優先、自動播放限制、HLS.js 致命錯誤清理、RTC 替代入口、FLV 播放失敗不停止分析、無播放能力時仍能解析跨網路區塊的原始 FLV 音訊 tag 與時間戳、來源選單會從 SRS stream API 填入並同步 app/stream，以及 WebRTC 掉幀率以滾動窗平滑（`computeFrameDropRates`）。另涵蓋 AVC 設定封包排除、短 GOP 保留及最大值提示語意。在 ui 目錄執行 `npm test -- src/pages/PushDiag.test.js`。

本機瀏覽器已檢查頁籤與輸入錯誤提示；自動測試模擬原生 HLS 能力。尚未在實體 iPhone／Safari 與真實直播串流上驗證播放。

## 來源接收 (ingest)：分辨「來源少送」與「後段掉包」

推流診斷最上層「來源接收 (SRS API)」除了原有的 recv/send 位元率，現在會用 **60 秒窗**取樣 SRS 的累積計數器（`audio_frames`、`video_frames`、`recv_bytes`），算出實際到達 Oryx 的音訊／視訊封包率，並與本頁量到的輸出速率比較：

| 顯示 | 意義 |
| --- | --- |
| 接收音訊 46.7/秒（預期 46.9，100%） | 來源送達速率正常 |
| 接收音訊 37.4/秒（預期 46.9，80%）⚠ 來源音訊少送 | 缺口在推流端，Oryx 只是忠實轉送 |
| 接收正常，但本頁量測明顯低 | 才是 SRS 之後（consumer queue、代理或量測端） |

為什麼一定要 60 秒：同一個健康的 48kHz 串流實測 6 秒窗讀到 165/s、10 秒窗 70/s、30 秒窗 54.8/s、60 秒窗 46.88/s，而消費者同期是 46.86/s。推流端是成批送出，短窗只反映爆量瞬間，會把正常流量誤判成掉包。重新推流時 SRS 計數器歸零，本層會重置基準並重新累積 60 秒（詳情會列出重置次數）。

同一個數字也在 控制台 → 影片流 → 詳情（`接收音訊`）與 `streams/query` 的 `ingest` 欄位，三處共用同一套判定。
