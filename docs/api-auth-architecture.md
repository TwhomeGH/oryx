# API 認證架構與 HTTP Status Code 說明

> 本文說明 `platform/service.go` 中的 API 認證 middleware 運作方式、
> HTTP status code 對應邏輯，以及常見的認證流程。目的是讓之後維護時
> 不用在專案裡翻來翻去找「某個 500/401 到底是誰回的」。

## 概覽

```go
HTTP Request
  │
  ▼
┌─────────────────────────────────┐
│  middlewareAuthTokenInBody()    │  從 request body 讀 token
│  或 middlewareAuthTokenInURL()  │  從 query string 讀 token
│                                 │
│  Authenticate(apiSecret, token) │  比對 Bearer token
│         │                       │
│    ┌────┴────┐                  │
│  成功       失敗                │
│    │    ┌────▼──────────┐       │
│    │    │ WriteError    │       │  → 401 Unauthorized
│    │    │ (httpError)   │       │
│    │    │ return        │       │  不執行 next handler
│    │    └───────────────┘       │
│    ▼                            │
│  next.ServeHTTP()               │  繼續執行真正的 handler
└─────────────────────────────────┘
```

## 關鍵檔案

| 檔案 | 職責 |
| --- | --- |
| `platform/service.go:221-278` | 兩個 auth middleware 的實作 |
| `platform/service.go:218-228` | `httpError` 型別（自訂 HTTP status code） |
| `platform/service.go:555-630` | `/terraform/v1/mgmt/init` handler |
| `platform/service.go:632+` | `/terraform/v1/mgmt/check`、`login` 等 handler |
| `platform/utils.go:315` | `SRS_PLATFORM_SECRET` 常數定義 |
| `platform/utils.go:367` | `envApiSecret()` — 從環境變數讀 API secret |
| `platform/main.go:340-365` | 平台啟動時自動生成 `SRS_PLATFORM_SECRET` 並寫入 Redis |

## Auth Middleware

### middlewareAuthTokenInBody（`service.go:256`）

**使用方式**：包在需要認證的 handler 外面。

```go
handler.Handle(ep, middlewareAuthTokenInBody(ctx, http.HandlerFunc(func(...) {
    // 這裡的 handler 已經通過認證
})))
```

**運作流程**：

1. 讀取 request body → 暫存到 `bodyReader`
2. 從 body 解析 `token` 欄位（JSON）
3. 呼叫 `Authenticate(apiSecret, token, r.Header)` 比對
4. **成功**：執行 `next.ServeHTTP(w, r)`
5. **失敗**：回應 `401 Unauthorized`，**不執行** next handler

**使用的端點**（全部在 `service.go` 中）：

| 端點 | 行號 | 說明 |
| --- | --- | --- |
| `/terraform/v1/mgmt/check` | 632 | 檢查系統狀態 |
| `/terraform/v1/mgmt/login` | 797 | 登入 |
| `/terraform/v1/mgmt/status` | 855 | 系統狀態查詢 |
| `/terraform/v1/mgmt/bilibili` | 892 | Bilibili 配置 |
| `/terraform/v1/mgmt/tutorials` | service.go | 教程清單 manifest（伺服器端，/data/tutorials.json） |
| `/terraform/v1/mgmt/envs` | 800 | 環境變數查詢 |
| `/terraform/v1/mgmt/token` | 785 | Token 管理 |
| `/terraform/v1/hooks/srs/*` | srs-hooks.go | SRS 回調 |
| `/terraform/v1/ffmpeg/camera/*` | camera-live-stream.go | IP 攝影機 |
| `/terraform/v1/ffmpeg/transcode/*` | transcode.go | 轉碼 |
| `/terraform/v1/ffmpeg/forward/*` | forward.go | 轉推 |
| `/terraform/v1/ai/*` | transcript.go, ocr.go, dubbing.go | AI 服務 |

### middlewareAuthTokenInURL（`service.go:230`）

**運作流程**：

1. 從 `r.URL.Query().Get("token")` 讀 token
2. 將 token 設到 `Authorization: Bearer <token>` header
3. 呼叫 `Authenticate(apiSecret, "", r.Header)` 比對
4. 成功/失敗行為同上

**使用的端點**：帶有 `?token=` 查詢參數的 URL（主要是 DJI Callback）。

## httpError 與 Status Code 對應

### httpError 型別（`service.go:218`）

```go
type httpError struct {
    err    error
    status int
}

func (e *httpError) Error() string { return e.err.Error() }
func (e *httpError) Status() int   { return e.status }
```

實作了 `ohttp.HTTPStatus` interface，讓 `ohttp.Error()` 使用自訂 status code。

### Status Code 決策邏輯

`ohttp.WriteError()` → `ohttp.Error()` 的判斷鏈（`go-oryx-lib/http/http.go:92-126`）：

```go
error
  ├── SystemComplexError  → 走 FilterCplxSystemError（帶 code + message）
  ├── SystemError (int)   → 走 FilterSystemError（帶 code）
  ├── AppError            → 走 FilterAppError（帶 code + data）
  ├── HTTPStatus          → 用 error 自己的 Status()
  └── 其他                → http.StatusInternalServerError (500)
```

**重點**：如果 error 沒實作 `HTTPStatus`，一律回 500。這就是之前 auth 失敗
回 500 的原因——`errors.Wrapf(err, "authenticate")` 產生的是普通 error。

### 修改後的行為

修改後，auth 失敗使用 `&httpError{err, status: http.StatusUnauthorized}`：

```go
ohttp.WriteError(ctx, w, r, &httpError{err: err, status: http.StatusUnauthorized})
```

| 情境 | Status Code | 說明 |
| --- | --- | --- |
| Auth 失敗（token 不對/為空） | **401** Unauthorized | `middlewareAuthTokenInBody` / `InURL` |
| API 內部錯誤 | **500** Internal Server Error | handler 自身的 `ohttp.WriteError` |
| 請求格式錯誤 | **500** → 應改為 400 | handler 自身的 error（未實作 HTTPStatus） |
| 查詢 init 狀態 | **200** | `/terraform/v1/mgmt/init`（NoAuth） |

## 認證流程

### 首次初始化

```go
1. 平台啟動
   └─ main.go:340-365 — 從 Redis 讀 SRS_PLATFORM_SECRET
      ├─ 有值 → 使用既有 secret
      └─ 無值 → 隨機生成 32B hex → 寫入 Redis → os.Setenv

2. 測試呼叫 /terraform/v1/mgmt/init（NoAuth）
   └─ service.go:555-630
      ├─ password 為空 → 回傳 {init: true/false}（查詢用）
      ├─ 已初始化 → 回傳 "already initialized" 錯誤
      └─ 未初始化 → 寫 .env → 回傳 {token, bearer}
         └─ bearer = envApiSecret() = 平台的 SRS_PLATFORM_SECRET

3. 測試用 bearer 更新 *apiSecret
   └─ 後續 API 呼叫帶上正確的 Bearer token
```

### 正常運作（已初始化）

```go
1. 客戶端帶 Authorization: Bearer <SRS_PLATFORM_SECRET>
2. middlewareAuthTokenInBody 讀 body 中的 token，或用 header 的 Bearer
3. Authenticate() 比對 apiSecret
4. 通過 → 執行 handler
5. 不通過 → 回 401
```

## Authenticate 函數

`Authenticate()` 定義在 `go-oryx-lib` 中，比對邏輯：

- 從 `Authorization: Bearer <token>` header 取 token
- 或從 body 的 `token` 欄位取
- 與 `apiSecret` 比對（字串相等）
- 匹配 → nil（成功）
- 不匹配 → error（被 middleware 包成 401）

## 安全設計要點

1. **init/login 端點不包 auth middleware** — 用裸 `HandleFunc` 註冊，
   首次設定密碼不需要先有 secret
2. **init 端點不可重設** — `envMgmtPassword() != ""` 時直接回錯誤，
   防止密碼被覆蓋
3. **auth 失敗不執行 handler** — middleware 在寫完 401 後 `return`，
   不會繼續執行 `next.ServeHTTP`（之前有 bug，已修復）
4. **SRS_PLATFORM_SECRET 自動生成** — 平台啟動時從 Redis 讀或隨機生成，
   不需要人工設定

## 輪替 ApiSecret（手動重置）

設定 → 站點 → ApiSecret 的「重新產生」按鈕，對應 `POST /terraform/v1/mgmt/secret/update`（需要目前有效的 bearer token）。

| 步驟 | 行為 |
| --- | --- |
| 1 | 產生新值 `srs-v2-<32 hex>`（格式不變） |
| 2 | 寫入 Redis `SRS_PLATFORM_SECRET` 的 `token` 與 `update` |
| 3 | 立即 `os.Setenv`，下一個請求就只接受新值 |
| 4 | 回應新值；設定頁同時把它寫回瀏覽器 localStorage，避免操作者被登出 |

**Redis 是權威來源**：環境變數 `SRS_PLATFORM_SECRET` 只在第一次啟動、Redis 尚無值時當種子。之後每次啟動都以 Redis 的值覆寫 env，所以從介面輪替不會在重啟後被舊的 env 種子蓋回去。

注意：舊值在回應回傳前就失效，任何使用舊值的腳本、API 用戶端或外部整合都必須同步更新；輪替不會影響正在進行的串流或轉播。

## 診斷 token（短效、唯讀）

平台原本只有一把永久 root secret：要讓本機腳本或其他代理程式查診斷資料，就必須交出完整權限、而且只能靠整把輪替來撤銷。診斷 token 補上這個缺口。

| 端點 | 用途 |
| --- | --- |
| `POST /terraform/v1/mgmt/diag/token` | 產生 token（需 root secret）；body `{ttlMinutes, note}` |
| `POST /terraform/v1/mgmt/diag/token/list` | 列出 token（不含值）與最近使用紀錄 |
| `POST /terraform/v1/mgmt/diag/token/revoke` | 撤銷單筆 `{id}` 或全部 `{all:true}` |

| 性質 | 內容 |
| --- | --- |
| 格式 | `diag-v1-<32 hex>` |
| 儲存 | Redis `SRS_DIAG_TOKENS`，只存 SHA-256，不存明文 |
| 有效期 | 5–120 分鐘（預設 30），每次請求都檢查 |
| 權限 | **唯讀白名單**，見下；其他一律拒絕 |
| 撤銷 | 單筆或全部；撤銷後立刻失效 |
| 稽核 | `SRS_DIAG_TOKEN_USES`（最近 200 筆）：時間、token id、路徑、action、來源 IP |
| 顯示 | 只在產生時回傳一次；設定頁可複製 |

### 唯讀白名單

- `mgmt/streams/query`、`mgmt/streams/fps`
- `mgmt/disk/query`、`mgmt/gpu/query`、`mgmt/srs/health/query`、`mgmt/record/query`、`mgmt/rtc/query`、`mgmt/redis/query`、`mgmt/callback/query`、`mgmt/versions`
- `ffmpeg/forward/streams`
- `ffmpeg/forward/secret` 的 `query`、`alerts`、`metrics`、`sessions`、`origin`、`timing`

明確拒絕：`secret/query|update`、`diag/token*`、所有設定 update、`forward` 的 `update|delete|end|toggle|alerts-ack`。

### 使用範例

```bash
TOKEN=$(curl -s -X POST http://localhost:882/terraform/v1/mgmt/diag/token \
  -H "Authorization: Bearer $ROOT_SECRET" -H 'Content-Type: application/json' \
  -d '{"ttlMinutes":30,"note":"audio diagnosis"}' | jq -r .data.token)

curl -s -X POST http://localhost:882/terraform/v1/mgmt/streams/query \
  -H "Authorization: Bearer $TOKEN" -H 'Content-Type: application/json' \
  -d '{"app":"live","stream":"livestream"}'
```

### 為什麼不用 loopback 判斷

平台在容器內，host 經 `-p 2022:2022` 進來的來源位址是 Docker gateway（例如 `172.18.0.1`），不是 `127.0.0.1`；放行這個位址等於放行整台 host 與同 bridge 的容器，而真正的 loopback 只有容器內行程可達。token 機制不依賴網路拓樸，也能稽核與個別撤銷。
