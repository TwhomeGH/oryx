# 音訊異常窗口監測（內容 vs 交付）

> 一句話：**不要用「新連線的 media/wall」判定來源時間軸**。新連線會先吃掉 SRS 的 GOP cache／consumer queue，
> 讀取端可以用比真實時間快的速度把緩衝吃完；那代表「讀取端在追趕」，不是「來源時間軸變快」。

## 為什麼有這個工具

間歇性的音訊斷續，單次「現在看起來正常」沒有證明力；手動看 5 秒也無法知道前後發生什麼。
這個工具連續量測 10 秒窗口，正常窗口不落盤，異常才保留前後 FLV 與對時資料。

它同時分開兩個數字：

| 名詞 | 定義 | 用途 |
| --- | --- | --- |
| 內容速率 `contentPerSec` | 音訊 tag 數 ÷ 這些 tag 的 **PTS 跨度** | 判斷音訊內容是否真的少送 |
| 交付速率 `deliveryPerSec` | 音訊 tag 數 ÷ **封包到達**的牆鐘跨度 | 判斷讀取端是否在追趕緩衝 |
| `deliveryContentRatio` | 交付 ÷ 內容 | >1.05 視為追趕緩衝，該窗口不判定時間軸 |

## 使用方式

```bash
python scripts/tools/stream-audio-watch.py \
  --url http://localhost:882/live/livestream.flv \
  --duration 3600 --window 10 --warmup 15 \
  --app live --stream livestream \
  --api-base http://localhost:882 --token "$ORYX_TOKEN" \
  --app-log app-diagnostic.log --out .tmp/audio-watch
```

異常時寫出：

| 檔案 | 內容 |
| --- | --- |
| `anomaly-*.json` | 窗口指標、Oryx ingest、事件、App log 摘要 |
| `anomaly-*.flv` | 異常前後（`--pre`／`--post`）的原始 FLV |
| `summary-*.json` | 本次執行摘要與門檻 |

正常窗口不落盤；`--all-windows` 可輸出每個窗口（除錯工具本身用）。

## A/B：長期連線 vs 新連線

```powershell
pwsh scripts/tools/stream-audio-ab.ps1 `
  -URL http://localhost:882/live/livestream.flv -Stream livestream `
  -Duration 300 -FreshAfterSeconds 240 -Token $env:ORYX_TOKEN
```

| reader | 連線時間 | 預期 |
| --- | --- | --- |
| long-lived | 一開始 | 前段可能追趕，後段應為內容 ≈ 交付 |
| fresh | 推流 4 分鐘後 | 一開始 `deliveryContentRatio` 明顯 >1.05，之後回落 |

判讀：

| 觀察 | 結論 |
| --- | --- |
| long-lived 與 fresh 後段都 `contentPerSec ≈ 預期`（46.9/s） | 來源正常；先前的異常是量測方法或播放端 |
| 只有 fresh 前段比值高 | 追趕緩衝，不是來源 |
| 兩者後段 content 都低、`maxGapMs` 大 | 內容真的少送，才回頭查 App／網路 |
| 內容正常但觀眾仍斷音 | 往播放端（MSE buffer、延遲追趕）或 SRS 交付查 |

## 已知限制

- 只讀取，不多送負載；仍是一個額外 HTTP-FLV consumer。
- 交貨偏移只能對齊單一音訊封包（約 21ms），不能當唇音同步量測。
- 稀疏來源（p90 >1s）會被標成 `audio_gap`，那是內容真實缺口，不是本工具的誤判。
- 這個工具不能取代 App 自己的時間戳日誌；兩邊要對時，才能區分「App 交出」與「Oryx 交付」。

## 2026-12-13 的教訓

先前把新連線的 `media/wall = 1.24` 當成來源時間軸變快，結論錯誤。App 外部診斷同一時段顯示
`generated = 1.006×`、`sourceStep = 0.021333`、`corrections = 0`，SRS ingest 也是 46.8 包/秒。
修正後，工具只在內容層判定異常；交付層的追趕緩衝單獨標記，不再歸因來源。
