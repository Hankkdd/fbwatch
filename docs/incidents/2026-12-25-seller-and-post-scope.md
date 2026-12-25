# 2026-12-25：內文混到別人的貼文、賣家抓不到、同批重複通知

時間均為 Asia/Taipei。這份紀錄不包含真人姓名、貼文原文、Discord 認證或瀏覽器登入資料。

## 現象與證據

- 補抓內文後，部分貼文存到的內文、發文時間、地點是另一篇貼文的。
- 379 則貼文只有 18 則有 `seller_id`，而且多半是留言的人，不是發文的人。
- 同一個賣家貼到兩個社團的同一件商品，兩則都送出通知。12/5 前漏掉的 38 則重複裡，
  36 則是兩則落在同一批。

三者互相影響：去重與靜音、盯人都以 `seller_id` 為前提，沒有賣家就全部失效；
內文混到別篇，`content_key` 也跟著是錯的。

## 原因

**混文。** 貼文頁的內嵌 JSON 除了目標貼文（`CometSinglePostDialogContentQuery`），
還帶著首頁動態（`CometModernHomeFeedQuery`）裡別人的完整貼文，欄位名稱一模一樣，
先後順序不固定。解析器直接取全頁第一個 `message`、`creation_time`、`location_text`、
`listing_price`；等待載入時也是看到任何一個 `message` 就當作好了，
於是目標還沒出現就拿首頁動態的頂替。照片在找不到目標時同樣整頁全收。

**賣家。** FB 把商品貼文的作者連結從 `/groups/G/user/ID/` 改成
`/marketplace/profile/ID/?product_id=…`，解析器只認舊的。留言的連結仍是舊格式，
而且就在卡片裡面，於是有留言的貼文會把第一個留言者記成賣家。
另外 `Upsert` 在貼文已存在時不更新 `seller_id`，之後抓到也補不上。

**同批重複。** `sendPending` 整批送完才寫 `notified_at`。第二則送出前查資料庫，
看不到同一批剛送出的第一則；批次內的記憶體集合只比 `content_key`，
而第二則的內文還沒補抓，沒有鍵可比。兩道檢查都落空。

## 修正

- 詳情頁的每個欄位都依 JSON 的巢狀結構歸屬：屬於包住它、最內層、帶 `post_id`
  或商品 ID 的物件（`internal/parse/scope.go`）。貼文頁以網址裡的貼文 ID 為準，
  只取那一篇；留言與被分享的貼文不算。
- 目標沒出現就是未就緒，等到逾時算失敗，照原本最多三次的上限重試，不拿別篇頂替。
  目標出現但沒有文字仍算成功，內文留空。
- 商品頁照常可用：標明是別的商品或別篇貼文的欄位不收，沒標明歸屬的照舊。
- 留言查詢與 `repairlinks` 的載入判斷一併改成等目標出現。
- 作者優先認新格式，舊格式仍支援；卡片內層 `role="article"`（留言）與內文裡的連結
  不算。名字只從同一個人的連結取。找不到就留空，不猜。
- `Upsert` 在 `seller_id` 原本為空時補上，已有的不動。
- 每送完一則就立刻寫 `notified_at`。第二則會查到第一則而先扣住，兩邊內文都補到後
  相同就擋掉、不同就送出；補抓三次都失敗也會放行，不會卡住。
  標記寫不進去時整批停手並回報錯誤。
- parser version 升為 3。

## 驗證

- 用當天存下的真實貼文頁與先前的七份樣本離線核對，目標的內文、時間、照片都正確；
  把目標的 ID 換掉後回報未就緒。樣本含個資，沒有放進 repo。
- 每個問題都有回歸測試，並確認放到修正前的程式碼上會失敗。
- 同批去重的測試跑真的 Postgres，加上本機的假 webhook。

## 回填賣家

`repairsellers` 用資料庫裡已存的 `raw_html` 重新解析，更正 `seller_id`（包括目前記成
留言者的）並登記 `sellers`。不動 `notified_at` 與 `duplicate_of`，不送通知，
也不連 Facebook，所以不必暫停 collector。預設 dry run；寫入是單一 transaction。
解析不出的保留原值，`sellers.name` 只補空的。

```sh
docker exec fbwatch-postgres-1 pg_dump -Fc -U fbwatch -d fbwatch > backups/fbwatch-before-seller-repair.dump
docker exec fbwatch-collector-1 /app/repairsellers -since 2026-12-01T00:00:00+08:00
# 看過統計再寫入
docker exec fbwatch-collector-1 /app/repairsellers -since 2026-12-01T00:00:00+08:00 -apply
```

## 還沒處理的

- 修正前已經存錯的內文、時間、地點、照片不會自動更正，要重新載入那些貼文頁才行。
- 解析不出、但原本記成留言者的賣家會保留原值，統計裡另外列出則數。
- 沒有真實的商品頁樣本，商品頁那條路只用編造的資料驗證過。
