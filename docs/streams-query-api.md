# 串流查詢 API：單流精確查詢

> 對應上游 PR [#210](https://github.com/ossrs/oryx/pull/210)（本 fork 已套用）。

## 功能說明

`POST /terraform/v1/mgmt/streams/query` 原本只會回傳**全部**活躍串流清單。
套用 #210 後支援三個可選參數 `vhost`、`app`、`stream`——三個都帶時，
改用 Redis 精確鍵查詢（HGet），只回傳那一路串流：

| 呼叫方式 | 行為 | 底層操作 |
| --- | --- | --- |
| 只帶 token | 回傳全部活躍串流（原有行為，不變） | `HGETALL` |
| 帶齊 vhost + app + stream | 只回傳該路串流；不存在回空陣列 | `HGET` |

## 請求格式

```json
{
  "token": "<認證令牌>",
  "vhost": "__defaultVhost__",
  "app": "live",
  "stream": "my-stream-01"
}
```

---

## 「token」是哪一組？（兩種都可以）

| 來源 | 取得方式 | 特點 |
| --- | --- | --- |
| **① 登入 session token** | 用管理密碼呼叫登入 API 換取（見下方範例） | 就是 WebUI 登入後瀏覽器自動使用的那組 JWT；**有過期時間** |
| **② API 密鑰** | WebUI「系統設定 → OpenAPI」區塊顯示並可一鍵複製 | **永不過期**，推薦給腳本/監控長期使用 |

> 對應關係：① 放 body 的 `"token"` 欄位；② 不放 body，改放 HTTP Header
> `Authorization: Bearer <API密鑰>`。兩者擇一即可。

### 方式 ②：API 密鑰（推薦）

```bash
curl -s -X POST http://localhost:2022/terraform/v1/mgmt/streams/query \
  -H 'Content-Type: application/json' \
  -H 'Authorization: Bearer <你的API密鑰>' \
  -d '{"vhost":"__defaultVhost__","app":"live","stream":"my-stream-01"}'
```

### 方式 ①：先登入換 token 再查詢

```bash
# 1. 用管理密碼換 session token
TOKEN=$(curl -s -X POST http://localhost:2022/terraform/v1/mgmt/login \
  -H 'Content-Type: application/json' \
  -d '{"password":"<你的管理密碼>"}' | grep -o '"token":"[^"]*"' | cut -d'"' -f4)

# 2. 帶著 token 查詢
curl -s -X POST http://localhost:2022/terraform/v1/mgmt/streams/query \
  -H 'Content-Type: application/json' \
  -d "{\"token\":\"$TOKEN\",\"vhost\":\"__defaultVhost__\",\"app\":\"live\",\"stream\":\"my-stream-01\"}"
```

## 使用範例

### 查全部串流（向下相容）

```bash
curl -s -X POST http://localhost:2022/terraform/v1/mgmt/streams/query \
  -H 'Content-Type: application/json' \
  -d '{"token":"<token>"}'
```

### 精確查詢某一路串流

```bash
curl -s -X POST http://localhost:2022/terraform/v1/mgmt/streams/query \
  -H 'Content-Type: application/json' \
  -d '{
    "token": "<token>",
    "vhost": "__defaultVhost__",
    "app": "live",
    "stream": "my-stream-01"
  }'
```

回應：

```json
{
  "code": 0,
  "data": {
    "streams": [
      {
        "vhost": "__defaultVhost__",
        "app": "live",
        "stream": "my-stream-01",
        "url": "rtmp://127.0.0.1/live/my-stream-01",
        "client": "<client-id>",
        "update": "2026-08-25T19:30:08Z"
      }
    ]
  }
}
```

串流不存在時 `data.streams` 為空陣列 `[]`（HTTP 仍是 200）。

### `uptime`：區分「本次連線」與「串流連續」

SRS 的 `clients[].alive` 是**這條推流 TCP 連線**的秒數，推流端每次重連都從 0 起算。為了回答
「這條流已經播多久」，回應另外提供 `uptime`，由平台的 `on_publish`／`on_unpublish` 事件推算：

```json
"uptime": [
  {
    "stream": "live/my-stream-01",
    "live": true,
    "sessionStartedAt": "2026-11-29T09:25:27+08:00",
    "continuousSince": "2026-11-29T08:49:35+08:00",
    "reconnects": 3
  }
]
```

| 欄位 | 意義 |
| --- | --- |
| `live` | 最新一筆事件是 `on_publish`；離線的串流不會出現在陣列中 |
| `sessionStartedAt` | 目前這條連線的開始時間（等於 SRS `alive` 的起點） |
| `continuousSince` | 連續播出的起點；60 秒內的重連視為同一場直播 |
| `reconnects` | 這段連續時間內摺疊掉的重連次數 |

只回報時間戳、不回報秒數，讓前端在兩次輪詢之間也能自行累加。

---

## 參數值從哪裡來？

不確定 vhost/app/stream 的值？先呼叫一次「查全部」，從回應的每筆串流物件中
直接抄這三個欄位。Oryx 預設推流的 vhost 是 `__defaultVhost__`，app 通常是
`live`（可在推流設定中自訂）。

## 典型使用場景

1. **監控輪詢**：外部監控腳本每 5 秒確認某一路關鍵串流是否在線，
   不必每次拉全表再過濾
2. **轉推前檢查**：設定 forward/camera 任務前，先精確確認來源串流存在
3. **前端單流狀態卡**：UI 只需顯示某一串流狀態時減少資料量

> 注意：三個參數是「全帶才生效」的設計——只帶其中一兩個會退回查全部的行為。

---

## 相關端點對照

| 端點 | 用途 |
| --- | --- |
| `/terraform/v1/mgmt/streams/query` | 查詢活躍串流（本文） |
| `/terraform/v1/mgmt/streams/fps` | 探測單路推流的實測 FPS、jitter 與波動標記（用 ffprobe 開真實 RTMP player，取樣固定 3 秒時間窗 `-read_intervals %+3`，非固定幀數，故探測延遲與幀率無關）；**2026-09 起三層節流**：Redis 快取（成功 8s / 失敗退避 10s）+ 同 stream singleflight + 全局限流序列化（同時只跑 1 支 ffprobe，limiter 忙碌時回傳 stale 值不排隊）。前端基於每路 stream 自己的滾動基準顯示，並推算預期幀間隔區間作參考；console 只在 Streams tab 啟用且頁面可見時輪詢（每路 ≥10s 一次）。**探測失敗一律回 `code:0` 並帶 `available:false`**（失敗不是伺服器錯誤）：`reason` 為 `timeout`（7 秒 deadline 或 ffprobe 讀取逾時）/ `no-frames` / `failed`，`error` 為 ffprobe 的原始訊息；成功則 `available:true` 並附 `fps`、`jitter_ms`、`abnormal`。探測使用 `context.WithoutCancel` 脫離請求生命週期（關閉分頁不會 SIGKILL ffprobe），並以 `-rw_timeout 4s` 讓 ffprobe 自己回報讀取逾時。錯誤原因以 `fmt.Errorf("%w")` 包裝保留——`go-oryx-lib/errors.Wrapf` 不實作 `Unwrap`，用它會讓 timeout 被降級成 failed。 |
| `/terraform/v1/mgmt/streams/kickoff` | 強制斷開某路串連（本就支援 vhost/app/stream 定位） |

## ingest：來源實際送達速率

`streams/query` 另外回傳 `ingest` 陣列，用 SRS 的累積計數器取樣（每 60 秒一個窗）算出**來源實際送進 Oryx 的速率**，而不是 App 自報的數字：

| 欄位 | 意義 |
| --- | --- |
| `stream` | `app/stream` |
| `audioPerSec` | 音訊封包到達率（每秒） |
| `expectedAudioPerSec` | 依串流自身取樣率與 AOT 推算的應有速率（48kHz AAC-LC = 46.875/s，HE-AAC = 23.4/s） |
| `audioRatio` | `audioPerSec / expectedAudioPerSec`；低於 0.95 會在影片流詳情標黃 |
| `videoPerSec` | 視訊封包到達率 |
| `recvKbps` | 來源位元率（kbps） |

判讀：

| 現象 | 結論 |
| --- | --- |
| `audioRatio` ≈ 1 | 來源送到 Oryx 的音訊速率正常 |
| `audioRatio` < 0.95 且 RTMP／HTTP-FLV 消費者量到的速率相同 | 缺口在來源端（App 的 RTMP 送出量少於它自報的影格數），不在 Oryx 後段 |
| SRS 計數器正常但消費者偏低 | 才是 SRS 之後（queue 或代理）的問題 |
| 短窗（<60s）數值偏高或偏低 | 推流端成批送出造成，**不是**掉包；只看 60 秒平均（實測同一條流 10s 窗 70/s、30s 窗 54.8/s、60s 窗 46.88/s） |

2026-12-12 校準：以已知 46.88/s 的合成來源驗證，SRS 計數器讀到 47.5/s、消費者讀到 46.88/s，誤差約 1.3%，因此計數器可用於判斷來源端是否少送。

## ingestHistory：事後檢視接收速率

帶 `app` 與 `stream` 查詢時，回應另外包含 `ingestHistory`：平台每 10 秒把當下的 60 秒窗速率寫入 Redis（保留約 2 小時、720 點），所以收播後仍能回答「幾點幾分掉到 37/s」。

| 欄位 | 意義 |
| --- | --- |
| `time` | 取樣時間（RFC3339） |
| `audioPerSec` / `videoPerSec` | 當下的 60 秒平均到達率 |
| `recvKbps` | 當下的來源位元率 |
| `expectedAudioPerSec` / `audioRatio` | 預期音訊速率與比值 |

控制台 → 影片流 → 詳情會畫出這條趨勢（最低點與發生時間）。清單查詢不帶 `ingestHistory`，避免多流時回應膨脹。

## SRS 日誌輪替保留封存

SRS 本身不輪替日誌，平台在 16MB 時處理：先把目前的完整檔案複製為 `srs.log.1`（舊的 `.1`→`.2`→`.3`，保留 3 份），再把使用中的檔案截斷保留最新 4MB。SRS 以 `O_APPEND` 寫入，截斷後會接在新的結尾，不會留下空洞；封存檔讓事後追查不會只剩最後幾 MB。
