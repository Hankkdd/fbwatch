# 2026-12-11：通知跳到商品網頁與空內文污染

時間均為 Asia/Taipei。這份紀錄不包含賣家個資、Discord 認證或瀏覽器登入資料。

## 現象與證據

使用者回報：以前從 Discord 點通知會開啟 Facebook 的社團貼文；現在先開網頁，
部分顯示 Marketplace「此商品已無法購買」。有一則通知還出現大量重複的
`Facebook`、時間字樣、零寬字元和按鈕文字。

對照正式 DB、collector 日誌及 Discord 實際訊息：

- 12/5 的通知仍是 `/groups/<group>/posts/<post>/`。
- 12/9–12/11 修復前新增的 25 則，全是 `/commerce/listing/<listing>/`。
- 12/11 14:53:57 收到問題項目；14:54:04 詳情補抓成功，但描述為 0 字；
  同秒 Discord 收到污染的內文及商品網址。
- 12/10 另有一則同樣的空描述污染。故障不是 Discord 把文字或網址改壞：
  訊息與 DB 原有資料一致。

## 原因

這次取得的動態頁面中，時間連結的 `href` 是混淆的相對 query，沒有可用的
社團貼文路徑。解析器只認出附件的 commerce 連結，便將它當成通知網址。
原本「第一個匹配的連結決定 permalink」也會讓先出現的商品附件壓過後面的貼文連結。

商品詳情與動態頁的 `application/json` 資料仍提供真實對應：
商品物件的 `share_uri`，或包住該商品附件的 `Story.url` / `permalink_url`。
商品 ID 與對應的貼文 ID 不同；不能只換 URL 路徑，沿用同一個 ID。

問題貼文的 `story_message` 和詳情描述確實都是空的。解析器卻在空描述時
退回整張卡片的文字，於是把隱藏的輔助標籤、賣家、時間和按鈕送進通知。
「詳情補抓 0 字」對只有標題與照片的貼文本來就是合理結果。

## 修正

- 仍以原本的項目 ID 儲存與去重，通知連結獨立解析，不改主鍵。
- 從 JSON 中建立商品與其所屬 Story 的對應。僅對 DOM 已辨識出的貼文套用，
  不把 JSON 裡的通知、聊天或推薦項目當新貼文。
- 以正在監控的 group ID 篩選，僅接受 Facebook HTTPS 的社團貼文路徑，
  統一為 `/groups/<group>/posts/<post>/`。多個候選無法判定時不猜測。
- DOM 本身有社團貼文連結時，優先於商品附件；保留第一個貼文錨點。
- 動態資料不足時，利用原本的詳情補抓取得分享網址；補抓未定案前暫緩
  發出仍然只有 commerce 連結的通知。原有重試上限仍保留。
- `Upsert` 與 `UpdateBody` 都能更新修正後的網址；後續只有商品連結的輪詢
  不會把社團網址改回去。主鍵和 `notified_at` 不變，因此不重發舊項目。
- 空描述保留空字串，由既有通知格式顯示商品標題；狀態判斷也可使用標題。
  清除舊資料中已確認的 `Facebook Facebook Facebook…` 介面文字。
- 照片歸屬使用實際貼文 ID，比對商品 ID 不會造成推薦貼文照片混入。
- parser version 升為 2。

## 驗證

- 原始故障動態頁離線重播：輸出只有商品標題和正確社團貼文網址，無介面雜訊。
- 回歸測試涵蓋不同商品／貼文 ID、商品錨點先出現、混淆時間網址、空描述、
  其他 Story、跨社團候選及非 Facebook 網域。
- `go test ./...`。
- 在獨立、名稱以 `_test` 結尾的 Postgres 測試庫驗證：修正後網址不被
  下一輪商品連結覆蓋、`notified_at` 保持原值、拒絕其他社團的詳情網址。
- 本機驗證不能代替 iPhone 的 App 跳轉測試；已恢復通知使用的社團網址格式。

## 資料修復與重跑

先備份 DB 並驗證備份目錄，再暫停 collector，避免同時操作已登入的 Chrome。
修復工具預設 dry run，不送出或修改 Discord 訊息；只處理指定日期後仍是
commerce 網址的資料。無法取得真實對應時保留原資料並回報。

```sh
docker exec fbwatch-postgres-1 pg_dump -Fc -U fbwatch -d fbwatch > /tmp/fbwatch-before-link-repair.dump
docker exec -i fbwatch-postgres-1 pg_restore --list < /tmp/fbwatch-before-link-repair.dump
docker exec fbwatch-collector-1 sh -c 'kill -STOP $(pidof collect)'
docker exec fbwatch-collector-1 /app/repairlinks -since 2026-12-09T00:00:00+08:00
# 審查 dry run 後，明確加上 -apply；兩次執行都會載入 Facebook，勿同時跑。
docker exec fbwatch-collector-1 /app/repairlinks -since 2026-12-09T00:00:00+08:00 -apply
docker exec fbwatch-collector-1 sh -c 'kill -CONT $(pidof collect)'
```

不論工具成功與否都要恢復 collector。修復不重置通知時間，不重新排入舊通知。
Discord 既有歷史訊息不會隨 DB 更新而自動改寫；後續新通知使用修正後的格式。

離線檢查一份動態頁，不連 DB 或 Chrome：

```sh
go run ./cmd/repairlinks -snapshot /path/to/feed.html -group <group-id>
```
