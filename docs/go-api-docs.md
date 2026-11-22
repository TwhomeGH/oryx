# Go 內部 API 怎麼查（go doc）

**一句話**：Go 沒有可直接用在 Oryx 的「DocC 式網站」——`pkgsite` 不為 `package main` 產生符號文件——所以內部 API 用 `go doc`，對外契約用 [API 參考](api-reference.md) 與 [OpenAPI](../platform/containers/www/api/openapi.json)。

## 為什麼沒有 Go API 網站

| 工具 | 用途 | 對 Oryx 的結果 |
| --- | --- | --- |
| `go doc` | 終端查詢，讀原始碼註解 | ✅ 可用（本文件） |
| `pkgsite` | pkg.go.dev 的渲染器，可本機起服務 | ❌ `platform/` 是 `package main`，符號不產生文件（官方 issue [#65731](https://github.com/golang/go/issues/65731)，關閉為 not planned） |
| `gomarkdoc` | AST → Markdown，可掛 Pages | 可行，但 341 個匯出函式多為 HTTP handler 內部實作，全量網站價值低、且需長期同步 |

若未來真的需要瀏覽式網站，先做結構重構：把 forward／record／timing／SRS hooks 抽成 `internal/` 套件，`pkgsite` 才有意義（屆時模組邊界也會變清楚）。

## 常用查法

全部在 `platform/` 目錄執行（該目錄有 `go.mod`）：

```bash
cd platform

go doc                     # 套件總覽
go doc ProgramBus          # 型別（含方法清單）
go doc ProgramBus.Run      # 單一方法
go doc -src ForwardTask.markFailure   # 連原始碼一起看（含未匯出符號）
go doc -all . | less       # 全量（目前約 2,300 行）
```

在容器裡執行（不想在本機裝 Go）：

```bash
docker run --rm -v "F:\oryx:/oryx" -w /oryx/platform golang:1.26 go doc ProgramBus
```

## 註解規範（CI 會檢查）

- 匯出符號的註解**以符號名開頭**：`// ProgramBus keeps an internal program stream always published…`
- 套件層級的說明寫在 `main.go` 的 `package main` 上方。
- 方法與型別同等對待：`go doc` 會把方法收在型別底下。

CI 的 `check-api-reference` job 會跑註解基線檢查：

```bash
go run scripts/tools/godoccheck.go -dir platform -check
```

規則（棘輪）：

- 每個檔案允許的「無註解匯出符號數」記在 `scripts/tools/go-doc-baseline.json`（目前 25 個檔案、322 個）。
- **新增**無註解的匯出符號 → 該檔案的計數上升 → CI 失敗。
- 刪除符號或補上註解 → 計數下降 → 直接通過。
- 只有刻意的決定（例如產生的檔案）才更新基線：

```bash
go run scripts/tools/godoccheck.go -dir platform -update
```

## 相關文件

- [API 參考（HTTP 端點）](api-reference.md)
- [API 認證架構與 Status Code](api-auth-architecture.md)
- [系統架構與程式碼地圖](forward-architecture.md)
