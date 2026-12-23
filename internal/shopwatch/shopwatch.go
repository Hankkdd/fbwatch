// Package shopwatch 抓取 7-11 賣貨便的賣場並通知變動。
//
// 與 FB 那條路完全獨立：純 HTTP、不碰瀏覽器、不碰登入態。
// 它由自己的 shops 服務輪詢，FB 熔斷、Chrome 卡住或帳號被封都不會讓它停下來。
package shopwatch

import (
	"context"
	"errors"
	"fmt"
	"log"
	"time"

	"fbwatch/internal/keyword"
	"fbwatch/internal/myship"
	"fbwatch/internal/notify"
	"fbwatch/internal/store"
)

// 同一個賣場連續失敗幾次才告警。
//
// 單次失敗很常見（連線抖動、對方重啟），每次都叫會變成雜訊而沒人看。
// 但一直失敗下去也不該安靜：2026-10-27 發現一個賣場連續失敗了十天，
// 每分鐘在日誌裡留一行，沒有任何人知道。
//
// 三個門檻，因為三類錯誤的處置都不一樣：
//
//   - 站台沒反應會自己好。10 分鐘的維護不值得叫人起來，30 分鐘才值得。
//   - 版型變了要改程式，一分鐘都不該等。
//   - 抓取不完整的方向跟前兩者相反 —— 其他失敗是「沒拿到資料」，重試就好；
//     截斷是「拿到了但不敢採信，主動丟掉」，保護機制在這期間把所有商品變動
//     （包含真實的完售與下架）全部擋在外面。連續擋三輪代表要嘛抓取持續不完整，
//     要嘛賣家真的清了四成以上的貨，而後者會讓保護機制永遠擋著，自己不會好。
const (
	AlertAfter      = 5  // 版型類：抓到頁面但解析不出商品、非 5xx 的 HTTP 錯誤
	AlertAfterSite  = 15 // 站台類：連不上、超時、5xx
	AlertAfterTrunc = 3  // 截斷類：商品數掉四成以上
)

// OfflineRecheck 是賣場下架後多久回去看一次。賣家常常只是暫時關店，
// 所以不能就此不管；但每輪都看又只是在打一個已知關著的頁面。
const OfflineRecheck = 30 * time.Minute

// shopStore 是 Watcher 用到的資料庫操作，抽出來讓測試不必接 Postgres。
type shopStore interface {
	EnabledShops(ctx context.Context) ([]store.Shop, error)
	MarkShopOffline(ctx context.Context, id string, at time.Time) error
	MarkShopOnline(ctx context.Context, id string) error
	SyncShopItems(ctx context.Context, shopID string, items []myship.Item, now time.Time) (events int, seeded bool, err error)
	PendingShopEvents(ctx context.Context, limit int) ([]store.ShopEvent, error)
	MarkShopEventsNotified(ctx context.Context, ids []int64, now time.Time) error
	MarkAllShopEventsNotified(ctx context.Context, shopID string, now time.Time) error
	EnabledKeywords(ctx context.Context) ([]keyword.Rule, error)
	RecordPoll(ctx context.Context, groupID string, ranAt time.Time, parsed, newItems int, dur time.Duration, runErr error) error
}

// Watcher 跨輪保留每個賣場的連續失敗計數，所以整個行程只建一個。
type Watcher struct {
	st       shopStore
	dc       *notify.Discord
	summonID string
	fetcher  *myship.Fetcher
	fails    *Failures
	now      func() time.Time

	// offlineChecked 是下架中的賣場上次檢查的時間。只放記憶體：重啟後多看一次無妨。
	offlineChecked map[string]time.Time

	// Beat 在每個賣場開始前呼叫，給呼叫端接看門狗用。可以是 nil。
	Beat func(where string)
}

// New 建立 Watcher。summonID 是比價 bot 的 Discord 使用者 ID，空字串代表不召喚。
func New(st *store.Store, dc *notify.Discord, summonID string) *Watcher {
	return newWatcher(st, dc, summonID)
}

func newWatcher(st shopStore, dc *notify.Discord, summonID string) *Watcher {
	return &Watcher{
		st: st, dc: dc, summonID: summonID, fetcher: myship.NewFetcher(), fails: NewFailures(),
		now: time.Now, offlineChecked: map[string]time.Time{},
	}
}

func (w *Watcher) beat(where string) {
	if w.Beat != nil {
		w.Beat(where)
	}
}

// Failures 記住每個賣場連續失敗幾次，以及告警過了沒。
// 成功一次就歸零，所以恢復之後再壞還會再叫一次。
type Failures struct {
	n       map[string]int
	alerted map[string]bool
}

func NewFailures() *Failures {
	return &Failures{n: map[string]int{}, alerted: map[string]bool{}}
}

func (s *Failures) OK(id string) {
	delete(s.n, id)
	delete(s.alerted, id)
}

// Fail 累計一次失敗，回傳這次要不要告警（只在跨過門檻那次回 true）。
//
// after 由當下這次的錯誤類型決定，不是固定值。計數本身共用：
// 連續失敗就是連續失敗，中途錯誤類型換了也不該歸零。
func (s *Failures) Fail(id string, after int) bool {
	s.n[id]++
	if s.n[id] >= after && !s.alerted[id] {
		s.alerted[id] = true
		return true
	}
	return false
}

// AlertFor 依錯誤類型決定告警門檻與標題。
//
// 標題必須指對方向：站台沒反應要你等，版型變了要我改程式。
// 兩者都寫成「可能是版型變了」的話，每則告警都得讀第二行才知道該不該理，
// 久了就不會讀了。
func AlertFor(err error) (after int, headline string) {
	switch {
	case errors.Is(err, myship.ErrSiteUnavailable):
		return AlertAfterSite, "賣貨便站台沒反應，通常會自己好"
	case errors.Is(err, store.ErrIncompleteFetch):
		return AlertAfterTrunc, "連續判定抓取不完整，商品變動已被擋住 —— 若賣家真的清了貨要手動確認"
	}
	return AlertAfter, "抓到頁面但解析不出商品，可能是版型變了"
}

// Run 跑一輪：抓所有啟用中的賣場，再把待送的變動通知出去。
//
// 每個賣場不論成功或失敗都寫一筆 poll_runs。2026-11-02 想回答
// 「午夜是不是每天都掛」時才發現賣貨便這條路從來沒留紀錄，
// 只有 FB 社團有 —— 沒有紀錄就只能看容器還沒輪替掉的那段日誌。
func (w *Watcher) Run(ctx context.Context) error {
	shops, err := w.st.EnabledShops(ctx)
	if err != nil || len(shops) == 0 {
		return err
	}
	now := w.now()

	for _, sh := range shops {
		if sh.OfflineSince != nil {
			if now.Sub(w.offlineChecked[sh.ID]) < OfflineRecheck {
				continue
			}
			w.offlineChecked[sh.ID] = now
		}

		// 逐個賣場報到：賣場數量會成長，整批算一次的話總耗時遲早超過看門狗上限
		w.beat("賣貨便 " + sh.ID)

		start := time.Now()
		items, err := w.fetcher.Fetch(ctx, sh.ID)
		if errors.Is(err, myship.ErrShopOffline) {
			// 賣家把賣場關了。講一次，之後降成低頻檢查，等它重新上架。
			w.record(ctx, sh.ID, start, 0, 0, err)
			if sh.OfflineSince == nil {
				w.goOffline(ctx, sh, now)
			}
			w.fails.OK(sh.ID)
			continue
		}
		if err != nil {
			log.Printf("[賣貨便 %s] 失敗: %v", sh.ID, err)
			w.record(ctx, sh.ID, start, 0, 0, err)
			after, headline := AlertFor(err)
			if w.fails.Fail(sh.ID, after) {
				w.alert(ctx, fmt.Sprintf("⚠️ **%s** 連續 %d 次抓取失敗 —— %s：\n`%v`",
					sh.Name, after, headline, err))
			}
			continue
		}
		if sh.OfflineSince != nil && !w.backOnline(ctx, sh, now) {
			continue
		}
		n, seeded, err := w.st.SyncShopItems(ctx, sh.ID, items, now)
		if err != nil {
			// 不要 return —— 一個賣場寫入失敗不該讓當輪剩下的賣場整個跳過。
			// 抓取成功但寫入失敗仍然是「這輪沒拿到這個賣場的變動」，
			// 所以照樣計入連續失敗，否則截斷保護會一直擋著而沒有人知道。
			log.Printf("[賣貨便 %s] 同步失敗: %v", sh.ID, err)
			w.record(ctx, sh.ID, start, len(items), 0, err)
			after, headline := AlertFor(err)
			if w.fails.Fail(sh.ID, after) {
				w.alert(ctx, fmt.Sprintf("⚠️ **%s** 連續 %d 輪 —— %s：\n`%v`",
					sh.Name, after, headline, err))
			}
			continue
		}
		w.fails.OK(sh.ID)
		w.record(ctx, sh.ID, start, len(items), n, nil)
		if seeded {
			// 首次只建基準，否則整個賣場會被當成新上架全部通知出去
			if err := w.st.MarkAllShopEventsNotified(ctx, sh.ID, now); err != nil {
				return err
			}
			log.Printf("[賣貨便 %s] 首次執行，%d 件設為基準不通知", sh.ID, len(items))
			continue
		}
		log.Printf("[賣貨便 %s] %d 件，變動 %d 筆", sh.ID, len(items), n)
	}
	return w.sendEvents(ctx)
}

// goOffline 記下賣場已下架並通知。寫不進去就先不通知，下一輪會再走到這裡。
func (w *Watcher) goOffline(ctx context.Context, sh store.Shop, now time.Time) {
	if err := w.st.MarkShopOffline(ctx, sh.ID, now); err != nil {
		log.Printf("[賣貨便 %s] 下架紀錄寫入失敗: %v", sh.ID, err)
		return
	}
	w.offlineChecked[sh.ID] = now
	w.alert(ctx, fmt.Sprintf("🏪 **%s** 的賣場已被賣家下架。\n每 %d 分鐘會回去看一次，重新上架就自動恢復追蹤。",
		sh.Name, int(OfflineRecheck.Minutes())))
}

// backOnline 恢復追蹤並通知。寫不進去就回傳 false，下一輪再試。
func (w *Watcher) backOnline(ctx context.Context, sh store.Shop, now time.Time) bool {
	delete(w.offlineChecked, sh.ID)
	if err := w.st.MarkShopOnline(ctx, sh.ID); err != nil {
		log.Printf("[賣貨便 %s] 恢復追蹤寫入失敗: %v", sh.ID, err)
		return false
	}
	w.alert(ctx, fmt.Sprintf("🏪 **%s** 的賣場重新上架了，已恢復追蹤。\n下架了 %s，這段期間的變動會接著通知。",
		sh.Name, offlineFor(now.Sub(*sh.OfflineSince))))
	return true
}

// offlineFor 把下架時間寫成人看的長度，只留最大的兩個單位。
func offlineFor(d time.Duration) string {
	d = d.Round(time.Minute)
	days, hours, mins := int(d.Hours())/24, int(d.Hours())%24, int(d.Minutes())%60
	switch {
	case days > 0:
		return fmt.Sprintf("%d 天 %d 小時", days, hours)
	case hours > 0:
		return fmt.Sprintf("%d 小時 %d 分鐘", hours, mins)
	}
	return fmt.Sprintf("%d 分鐘", mins)
}

// record 把一次賣場輪詢寫進 poll_runs，沿用 FB 那張表。
//
// group_id 放賣場編號（GM 開頭，欄位是純 TEXT 沒有外鍵），parsed 是抓到幾件，
// new_items 借來放這輪的變動筆數 —— 賣場沒有「新貼文」，變動數是最接近的對應。
//
// 寫失敗只記日誌不回傳錯誤：這是觀測資料，不該因為它讓整輪輪詢失敗。
func (w *Watcher) record(ctx context.Context, shopID string, start time.Time, parsed, changed int, runErr error) {
	if e := w.st.RecordPoll(ctx, shopID, start, parsed, changed, time.Since(start), runErr); e != nil {
		log.Printf("[賣貨便 %s] 輪詢紀錄寫入失敗: %v", shopID, e)
	}
}

func (w *Watcher) alert(ctx context.Context, msg string) {
	log.Print(msg)
	if !w.dc.Enabled() {
		return
	}
	if err := w.dc.Send(ctx, msg); err != nil {
		log.Printf("告警送出失敗: %v", err)
	}
}

func (w *Watcher) sendEvents(ctx context.Context) error {
	if !w.dc.Enabled() {
		return nil
	}
	events, err := w.st.PendingShopEvents(ctx, 20)
	if err != nil || len(events) == 0 {
		return err
	}
	rules, err := w.st.EnabledKeywords(ctx)
	if err != nil {
		return err
	}
	names, err := w.st.EnabledShops(ctx)
	if err != nil {
		return err
	}
	shopName := map[string]string{}
	for _, s := range names {
		shopName[s.ID] = s.Name
	}

	var sent []int64
	for _, e := range events {
		ev := notify.ShopEvent{
			Kind: e.Kind, ShopName: shopName[e.ShopID], ItemName: e.Name,
			OldPrice: e.OldPrice, NewPrice: e.NewPrice,
			OldQty: e.OldQty, NewQty: e.NewQty,
			ShopURL:  myship.ItemURL(e.ShopID, e.ItemID),
			ImageURL: myship.ImageURL(e.ShopID, e.Image),
			Used:     myship.ConditionLabel(e.Status) == "二手",
		}
		msg, summon := notify.ShopEventMessage(ev), ""
		if w.summonID != "" && ev.Summonable() && keyword.Summons(rules, e.Name) {
			summon = w.summonID
			msg = notify.WithMention(msg, w.summonID)
		}
		if err := w.dc.SendEmbedMentioning(ctx, msg, notify.ShopEventEmbed(ev), summon); err != nil {
			log.Printf("賣貨便通知送出失敗: %v", err)
			break
		}
		sent = append(sent, e.ID)
		time.Sleep(time.Second) // Discord webhook 有速率限制
	}
	if len(sent) == 0 {
		return nil
	}
	log.Printf("賣貨便已通知 %d 筆", len(sent))
	return w.st.MarkShopEventsNotified(ctx, sent, time.Now())
}
