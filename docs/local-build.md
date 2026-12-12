# 本地打包 Docker 映像

> 目的：改完程式碼想馬上驗證，不用等 GitHub Actions 排隊 + 建置（20~40 分鐘）。

## 前置需求

- Docker Desktop（建議 WSL2 後端，記憶體配額 ≥ 8GB，UI 的 npm build 吃記憶體）
- 磁碟空間約 10GB（基底映像 + 建置快取）
- **不需要**在本機安裝 Node.js 或 Go——所有編譯都在容器內完成

> 工具鏈備註（2026-08）：UI 已從 CRA 遷移到 **Vite**（Node 22）。
> `ui/vite.config.js` 內含 `%PUBLIC_URL%` / `%REACT_APP_LOCALE%` 佔位符替換、
> `.js` 檔的 JSX loader 設定與 dev proxy，屬於遷移關鍵配置，請勿刪除。

## 一條指令打包

> **必須在 clone 下來的 oryx 倉庫根目錄執行**（有 Dockerfile 的地方，例如 `F:\oryx`）。
> 在放 docker-compose.yml 的部署資料夾執行會報
> `failed to read dockerfile: no such file or directory`。

```bash
cd F:\oryx          # 換成你的倉庫路徑
docker build -t oryx:local .
```

這會在容器內依序完成：npm 安裝與 lint → 建置 UI（單一 bundle，多語系於 runtime 載入）→ 編譯 Go 平台 →
打包最終映像。

| 情境 | 預計耗時 |
| --- | --- |
| 第一次（無快取） | 30~60 分鐘（下載基底映像 + 全量編譯） |
| 之後再打包（有快取，程式有改動） | 15~30 分鐘（基底層走快取，但 make 階段會重跑） |
| 完全沒改程式再打包 | < 1 分鐘（全部命中快取） |

> [!WARNING]
> 注意：所有原始碼是在**同一個 RUN 層**裡編譯的，所以任何 Go/UI 檔案變動
> 都會重新觸發整個 make（含 UI）。Docker 快取主要省下的是基底映像、apt、
> youtube-dl 那些前置層。
>
> 2026-08：Dockerfile 已**移除 UPX 壓縮**（`upx --best --lzma` 那段）。
>
> 原因：UPX-LZMA 壓縮的 `srs`/`platform` binary 在程序啟動時自解壓，
> 在 GitHub Actions runner kernel 上會偶發 SIGSEGV（零輸出立即退出），
> 導致 CI 整合測試偶發失敗（`Start SRS failed`）。詳細見
> [local-test.md 常見問題](local-test.md)。

## 把本地映像套到 compose

### 方法 A：改名頂替（推薦，compose 不用動）

```bash
# 打包完成後，把本地映像掛上 compose 正在用的 tag
docker tag oryx:local ghcr.io/twhomegh/oryx:v5.22.16

# 重啟服務；--pull never 表示只用本地映像，不觸發遠端拉取
docker compose up -d --pull never
```

### 方法 B：compose 直接指到本地 tag

```yaml
services:
  oryx:
    image: oryx:local
```

```bash
docker compose up -d
```

## 進階：比照 CI 建置

Dockerfile 的 `make -j build` 會自己從 context 的原始碼建 platform 和 UI
（不依賴預先建好的 `ui/build`，避免快取/過時問題），所以不用先在本機建 UI：

```bash
docker build -t oryx:local .
```

BuildKit 會依輸入內容快取，UI 沒變的重複建置很快。

日常驗證用第一種就好，不必這麼麻煩。

## 匯出給其他機器

本地建好的映像可以用檔案方式搬移：

```bash
docker save -o oryx-local.tar ghcr.io/twhomegh/oryx:v5.22.16
# 複製 tar 到目標機器後
docker load -i oryx-local.tar
```

## 本地 vs CI 的分工

| 用途 | 用哪個 |
| --- | --- |
| 改碼後快速驗證、自用部署 | 本地打包（即建即用） |
| 正式發布版號、給其他機器匿名拉取 | push 觸發 CI（產 GHCR 版號映像 + latest） |

兩者不衝突：本地先驗證沒問題，再 push 讓 CI 出正式版。

## 靜態資源快取與版本化

`/players/*` 的 HTML 一律 `no-cache`，其餘 css/js 吃 **30 天**長快取。為了讓改動在部署後立刻生效，頁面把資源寫成 `player.css?v=__ORYX_VER__`，平台在服務 HTML 時把 `__ORYX_VER__` 換成**建置 revision**：

| 項目 | 值 |
| --- | --- |
| 來源 | 建置參數 `ORYX_REVISION`（CI 傳 `github.sha`，`local-deploy.ps1` 傳 `git rev-parse HEAD`） |
| 未帶參數 | 建置時把 `dev-<timestamp>` 寫進 `/etc/oryx-revision`，平台讀它 → 每次 build 仍會換網址 |
| 顯示 | `/terraform/v1/mgmt/versions` 只回產品版本；revision 用 `docker inspect` 的 `org.opencontainers.image.revision` 或頁面網址裡的 `?v=` 確認 |
| 效果 | 檔案沒變 → 照樣吃 30 天快取；換 build → 網址變 → 瀏覽器一定重抓 |

新增頁面時，本地 css/js 引用**必須**帶 `?v=__ORYX_VER__`（`PushDiag.test.js` 有守門測試，漏了會失敗）。CDN 資源不用加。

## Windows 已知坑：符號連結

repo 內有 Git 符號連結（如 platform/objs -> containers/objs）。
Windows 未開啟開發者模式時，checkout 會把它變成「內容為目標路徑的普通檔案」，
被複製進映像後 SRS 啟動會報 \open pid file=./objs/srs.pid: Not a directory\。

修復（一次性，本機已做過）：

```powershell
Remove-Item platform\objs -Force
New-Item -ItemType Junction -Path platform\objs -Target platform\containers\objs
git update-index --skip-worktree platform/objs
```

永久方案：Windows 設定開啟「開發人員模式」+ git config --global core.symlinks true，
之後重新 checkout 即為真符號連結。

---

## 一鍵本機部署與「目前跑哪個 build」

`scripts/tools/local-deploy.ps1`：建置 `oryx:local`（把 git 修訂與版本寫進映像標籤 `oryx.revision`／`oryx.version`），
並回報**正在執行的容器實際用哪個 build**、是否落後於最新建置；可一鍵重建。

```powershell
pwsh scripts/tools/local-deploy.ps1                     # 建置 + 回報
pwsh scripts/tools/local-deploy.ps1 -Check              # 只回報（不建置）
pwsh scripts/tools/local-deploy.ps1 -Deploy -ComposeDir "<你的 compose 目錄>"   # 重建套用（首次：指定並記住）
pwsh scripts/tools/local-deploy.ps1 -Deploy                                  # 之後：直接用記住的目錄
```

> **設定會記住**：帶一次 `-ComposeDir` 會把 compose 目錄（與 container/image）寫入
> `scripts/tools/local-deploy.ini`（已 gitignore），之後 `-Deploy` 免再指定；要改設定用
> `-ComposeDir "<新目錄>" -Save`。

輸出範例：

```text
source: version=v5.16.0 revision=f24f336e2209
==> 目前狀態
  build target : oryx:local  (bdba0b14237f)  rev=f24f336e2209  version=v5.16.0
  容器 oryx    : image=oryx:local  (9bb59c700af0)  rev=n/a（舊 build 無標籤）  -> 落後（需 -Deploy 重建）
```

- `build target`：`oryx:local` 這顆映像的 image ID ＋ `oryx.revision`／`oryx.version` 標籤。
- 容器列：正在跑的容器實際 image ID 與標籤；與最新建置 **image ID 不同即標「落後」**。
- `-Deploy`：在 compose 目錄 `docker compose up -d` 重建（`/data` volume 不動）。
- 反查某顆映像對應的 commit：`docker image inspect <id> --format '{{index .Config.Labels "oryx.revision"}}'`。

## 判斷「現在跑的是哪一個建置」

產品版本（`platform/version.go`）是原始碼常數，同一版號可以有無數次重建。要分辨實際執行的映像，看三個欄位：

| 欄位 | 來源 | 意義 |
| --- | --- | --- |
| `revision` | 建置時的 `ORYX_REVISION`（CI 為 commit sha，本機為 `HEAD` 加 `-dirty-<timestamp>`） | 這顆映像對應的原始碼 |
| `buildChannel` | `ORYX_CHANNEL`（`release` / `local` / `dev`） | 正式發版、本機建置、或未標記建置 |
| `buildTime` | 建置時寫入 `/etc/oryx-built-at` | 映像實際建置時間（與 revision 同一層，重建必定更新） |

查詢：`curl http://localhost:2022/terraform/v1/mgmt/versions`，或在 控制台 → 診斷 → **建構資訊**；頁尾也會顯示短修訂與非正式版標記（例如 `v5.22.16 · f5e2774 (local)`）。

`revision` 以 `dev-` 開頭代表未帶入 git 修訂（直接 `docker build .`），此時無法從執行中的容器判斷來源，卡面會標示「未標記修訂」。

## 直播中不允許部署

`local-deploy.ps1 -Deploy` 在偵測到 `SRS_STREAM_ACTIVE` 有流時會**直接拒絕**：

```
[拒絕] 目前有直播中的流：live/livestream
部署會重建容器（SRS 重啟、所有推流與觀眾斷線），建置期間的 CPU 負載也可能造成音訊斷格。
請收流後再部署；確定要中斷請加 -AllowWhileLive。
```

原因（2026-12-12 實際事故）：一次直播期間連續重建容器數次，SRS 的 `on_publish` 期間平台尚未就緒曾拒絕推流，App 重連後音訊速率一度只有 37/s（可聽見斷格），後續重啟與重連後恢復 46.9/s。重建屬於刻意中斷，因此改成預設拒絕、需要 `-AllowWhileLive` 明確覆寫；`-Check` 不受影響。
