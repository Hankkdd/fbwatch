# fbwatch

監看 Facebook 社團和賣場，有新貼文或變動就送 Discord。Go + Postgres，三個獨立服務共用一個資料庫：

- `cmd/collect`：開 Chrome 抓 Facebook。最脆弱，沒必要就別動。
- `cmd/shops`：輪詢 `internal/sources/` 底下的來源，不需要瀏覽器。
- `cmd/mcp`：唯讀查詢服務，給外部 bot 用。

## 文件

`docs/design-notes.md` 很長，記的是每個決定的理由。先用 `grep -n '^##'` 找到相關的一節再讀。
`docs/SPEC.md`、`docs/REQUIREMENTS.md` 是早期規劃，和程式不同時以程式為準。

## 規矩

- 加一個來源：照 `docs/design-notes.md` 的「架構」一節，範例是 `internal/sources/myship/`。
- 換或改 `shops` 的通知管道：照 `internal/watch/watch.go` 的 `Channel` 介面，範例是 `internal/notify/discord/`，在 `cmd/shops/main.go` 組裝。
- 來源之間不能互相引用，共用套件不能引用來源，核心和來源不能引用通知管道。測試會擋。
- 測試不碰外部網站，用假的 HTTP 回應。
- 不讀 `.env`，不連正式資料庫，不為了測試執行 `docker compose`。
- 註解和設計筆記寫中文，只寫程式看不出來的理由。commit 用英文一行 `<type>: <summary>`。
- 改了行為，同一個 commit 更新 `docs/design-notes.md` 對應的一節。

### 資料表

在 `internal/store/migrations/` 加一個編號接續的 `.sql`。所有服務每次啟動都會照檔名重跑全部，
所以每一句都要能重複執行，也不能放資料。來源自己的 SQL 放在來源的資料夾，連線用 `store.Pool()`。

### 環境變數

新增時四個地方一起改：讀取它的 `main.go`、`.env.example`、`compose.yaml` 裡那個服務的 `environment`、
`README.md` 的 Configuration。

## 檢查

全部通過才算完成。有裝 `cta` 就用它：自動開一次性資料庫，而且連不到外面，手動試跑也用它。

```bash
cta check
cta run -- <指令...>
cta report    # push 之後跑，把結果放到 PR 上
```

沒裝的話自己跑，和 CI 相同：

```bash
gofmt -l cmd internal    # 要沒有輸出
go vet ./... && go build ./...
go run github.com/golangci/golangci-lint/v2/cmd/golangci-lint@v2.15.0 run
go test -count=1 ./...
```

沒設 `FBWATCH_TEST_DSN` 時，資料庫測試會**安靜跳過**，看起來一樣是綠的。用一次性的資料庫跑：

```bash
name="fbwatch-test-$(basename "$PWD")"
docker run -d --rm --name "$name" --tmpfs /var/lib/postgresql/data -e POSTGRES_USER=fbwatch \
  -e POSTGRES_PASSWORD=fbwatch -e POSTGRES_DB=fbwatch_test -p 127.0.0.1::5432 postgres:17-alpine
until docker exec "$name" pg_isready -h 127.0.0.1 -U fbwatch -d fbwatch_test; do sleep 1; done
export FBWATCH_TEST_DSN="postgres://fbwatch:fbwatch@$(docker port "$name" 5432)/fbwatch_test?sslmode=disable"
go test -count=1 ./...
docker stop "$name"
```
