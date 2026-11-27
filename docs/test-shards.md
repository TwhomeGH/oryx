# 測試分片與 CI 並行

CI 把需要真實推流的測試（`WithStream`）拆成 3 個並行分片，讓回饋時間從約 20 分鐘降到 7–9 分鐘。
這份文件說明**為什麼不需要手動維護測試清單**，以及新增測試時會發生什麼。

## 規則（`test/media-suite.json`）

| 欄位 | 作用 |
| --- | --- |
| `always_include` | 名稱符合任一 pattern 的測試進分片，例如 `WithStream` |
| `exclude` | 否則，符合這些 pattern 的留在 image job 的 no-media 套件（`TestApi_`、`TestOpenAI_`、`TestSystem_`、`TestMain`） |
| `shards` | 分成幾組（目前 3） |
| `weights` | 各測試的實測秒數，用來平衡分組；未知測試用 `defaultWeightSec` |

**這裡沒有測試名稱清單。** 成員資格每次都由 `scripts/tools/gen-test-shards.py` 從 `test/*.go`
重新推導，workflow 只拿到算出來的分組（`matrix: ${{ fromJson(needs.envs.outputs.testShards) }}`）。

## 新增測試會怎樣

| 你新增的測試 | 結果 |
| --- | --- |
| `TestScenario_WithStream_NewThing` | **自動**進入某個分片，不需要改任何設定 |
| `TestApi_NewThing` | 自動留在 image job 的 no-media 套件 |
| 新前綴，例如 `TestFoo_NewThing` | CI **失敗**：`unclassified test(s): TestFoo_NewThing`，要求你選擇分片或排除 |

也就是說：不會「默默少測」，最差是紅色且訊息直接告訴你要改哪個規則。

## 為什麼不是一份固定的名字清單

先前版本用人工維護的分組清單，問題不是當下漏掉（守門會擋），而是**每次新增測試都要手動改兩份
workflow**，且分組會隨時間失衡。現在：

- 單一來源：`test/media-suite.json` 只有規則與權重；
- 兩個 workflow（`test.yml`、`pullrequest.yml`）都吃同一份推導結果；
- 守門 `gen-test-shards.py --check` 另外會檢查 workflow 仍使用 `fromJson(...)`，且不得出現
  inline `- group:` 清單（防止有人把清單貼回來）。

## 平衡分組與權重

- 權重來自一次真實 CI 執行的 per-test 耗時；新增測試先用 `defaultWeightSec`，跑過一次後可把
  實測值補進 `weights`（純效能調整，不影響正確性）。
- 分組採「重者先放、放進目前最輕的一組」，同時對同名權重排序確保**可重現**。

## 測試自足性

- 每個分片在**全新容器**上只跑 `init`＋自己的測試，因此測試之間不能依賴彼此留下的狀態；
- 子集以 `-test.shuffle=on` 執行：若某測試只是因為前面跑過才通過，隨機順序會暴露它，且失敗時
  會印出可重現的 seed；
- 環境前置（例如 `/data/upload` 寫入權限）集中在 `scripts/tools/prepare-test-env.sh`，所有 job
  共用，不再各自複製貼上。

## 指令

```bash
# 看目前分組與各組負載
python3 scripts/tools/gen-test-shards.py --pretty

# 只驗證（CI 用）
python3 scripts/tools/gen-test-shards.py --check

# 產生 matrix JSON（workflow 用）
python3 scripts/tools/gen-test-shards.py
```
