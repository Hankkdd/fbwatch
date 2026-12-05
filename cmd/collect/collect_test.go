package main

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"fbwatch/internal/keyword"
	"fbwatch/internal/parse"
	"fbwatch/internal/store"
)

// fakeStore 讓指定的貼文寫入失敗，其他照常成功
type fakeStore struct {
	failOn     map[string]bool
	failSeller map[string]bool
	allFail    bool
	seen       []string
}

var errBoom = errors.New("int4 塞不下")

func (f *fakeStore) UpsertSeller(_ context.Context, id, _ string) error {
	if f.allFail || f.failSeller[id] {
		return errBoom
	}
	return nil
}

func (f *fakeStore) Upsert(_ context.Context, _ string, l parse.Listing, _ time.Time) (bool, error) {
	if f.allFail || f.failOn[l.ID] {
		return false, errBoom
	}
	f.seen = append(f.seen, l.ID)
	return true, nil
}

func listings(ids ...string) []parse.Listing {
	var out []parse.Listing
	for _, id := range ids {
		out = append(out, parse.Listing{ID: id, SellerID: "s-" + id})
	}
	return out
}

func TestStoreItemsAllSucceed(t *testing.T) {
	f := &fakeStore{}
	stored, newIDs, failed, err := storeItems(context.Background(), f, "g", listings("a", "b", "c"), time.Now())
	if err != nil {
		t.Fatalf("不該有錯: %v", err)
	}
	if stored != 3 || len(newIDs) != 3 || failed != 0 {
		t.Errorf("stored=%d newIDs=%d failed=%d", stored, len(newIDs), failed)
	}
}

// 這就是 2026-10-16 停機的情境：一篇貼文的價格撐爆 int4。
// 它該被跳過，其他的照常寫入，整輪不算失敗 —— 不然熔斷會把整台停掉。
func TestStoreItemsSkipsOneBadListing(t *testing.T) {
	f := &fakeStore{failOn: map[string]bool{"bad": true}}
	stored, newIDs, failed, err := storeItems(context.Background(), f, "g", listings("a", "bad", "c"), time.Now())
	if err != nil {
		t.Fatalf("一則壞掉不該讓整輪失敗: %v", err)
	}
	if stored != 2 || failed != 1 {
		t.Errorf("stored=%d failed=%d, want 2/1", stored, failed)
	}
	if len(newIDs) != 2 {
		t.Errorf("成功的兩則都該列入新增，實得 %d", len(newIDs))
	}
	for _, id := range f.seen {
		if id == "bad" {
			t.Error("壞掉那則不該被寫進去")
		}
	}
}

// 賣家寫入失敗也只跳過那一則
func TestStoreItemsSkipsBadSeller(t *testing.T) {
	f := &fakeStore{failSeller: map[string]bool{"s-bad": true}}
	stored, _, failed, err := storeItems(context.Background(), f, "g", listings("a", "bad"), time.Now())
	if err != nil || stored != 1 || failed != 1 {
		t.Errorf("stored=%d failed=%d err=%v", stored, failed, err)
	}
}

// 全部失敗是另一回事：資料庫掛了、連線斷了。
// 這種要往上報，熔斷才接得到真正該停下來的狀況。
func TestStoreItemsReportsTotalFailure(t *testing.T) {
	f := &fakeStore{allFail: true}
	stored, _, failed, err := storeItems(context.Background(), f, "g", listings("a", "b"), time.Now())
	if err == nil {
		t.Fatal("全部失敗時應回報錯誤")
	}
	if stored != 0 || failed != 2 {
		t.Errorf("stored=%d failed=%d", stored, failed)
	}
	if !errors.Is(err, errBoom) {
		t.Error("應包住原始錯誤，不然看不出為什麼掛")
	}
	if !strings.Contains(err.Error(), "全部寫入失敗") {
		t.Errorf("錯誤訊息要說清楚: %v", err)
	}
}

// 沒有貼文不是錯誤，只是這輪沒東西
func TestStoreItemsEmptyIsNotAnError(t *testing.T) {
	f := &fakeStore{allFail: true}
	stored, _, failed, err := storeItems(context.Background(), f, "g", nil, time.Now())
	if err != nil || stored != 0 || failed != 0 {
		t.Errorf("stored=%d failed=%d err=%v", stored, failed, err)
	}
}

// 過濾的不對稱是這個功能的核心：命中就馬上送，沒命中要看內文定案了沒。
//
// feed 上的截斷內文可能根本還沒講到關鍵字（實測有貼文把品項列在第二段），
// 這時候判死會漏掉真正想要的貼文。漏掉比晚一輪嚴重得多。
func TestAllowSendsImmediatelyOnMatch(t *testing.T) {
	f := keyword.NewFilter([]string{"顏料"})
	// 內文還沒定案也照送 —— 已經命中了，等下去只是增加延遲
	send, decided := allow(f, "出售水性漆顏料一批", false, false)
	if !send || !decided {
		t.Errorf("命中就該馬上送並定案，實得 send=%v decided=%v", send, decided)
	}
}

func TestAllowHoldsWhenBodyNotFinal(t *testing.T) {
	f := keyword.NewFilter([]string{"顏料"})
	send, decided := allow(f, "清倉拍賣", false, false)
	if send {
		t.Error("沒命中不該送")
	}
	if decided {
		t.Error("內文還可能變豐富時不該定案 —— 下一輪補到完整內文要重判")
	}
}

func TestAllowDropsWhenBodyIsFinal(t *testing.T) {
	f := keyword.NewFilter([]string{"顏料"})
	send, decided := allow(f, "清倉拍賣", true, false)
	if send {
		t.Error("沒命中不該送")
	}
	if !decided {
		t.Error("內文已定案就該判死，否則會永遠留在佇列裡佔額度")
	}
}

// 沒設過濾的社團完全不受影響
func TestAllowPassesEverythingWithoutPatterns(t *testing.T) {
	f := keyword.NewFilter(nil)
	for _, final := range []bool{true, false} {
		send, decided := allow(f, "今天天氣真好，隨手拍的夕陽", final, false)
		if !send || !decided {
			t.Errorf("沒設過濾應該一律放行（final=%v）", final)
		}
	}
}

// 日誌要看得出濾掉了什麼。呼叫端傳的是 標題+"\n"+內文，
// 沒標題時第一行是空的，只取第一行會印出空白。
func TestFirstLineSkipsBlankLeadingLines(t *testing.T) {
	if got := firstLine("\n\n  \n今天天氣真好"); got != "今天天氣真好" {
		t.Errorf("實得 %q", got)
	}
	if got := firstLine("   \n  "); got != "(無內文)" {
		t.Errorf("全空白應該回可辨識的字串，實得 %q", got)
	}
}

// rulesFor 造一條主題規則，summon 決定命中時要不要叫比價 bot。
func rulesFor(summon bool) []keyword.Rule {
	r := keyword.NewRule("限量", "限量品出現了", 10, []string{"限量"})
	r.Summon = summon
	return []keyword.Rule{r}
}

func TestPostAlertWatchedSellerGetsALineWithoutAnyKeyword(t *testing.T) {
	p := store.Pending{SellerName: "阿狗", SellerWatched: true}
	got, _ := postAlert(rulesFor(false), p, "隨便賣點東西")
	if !strings.Contains(got, "阿狗") {
		t.Errorf("盯著的賣家發文就該有提示行，實得 %q", got)
	}
}

func TestPostAlertPutsTheSellerLineAboveTheTopicLine(t *testing.T) {
	p := store.Pending{SellerName: "阿狗", SellerWatched: true}
	got, _ := postAlert(rulesFor(false), p, "限量版出清")
	lines := strings.Split(got, "\n")
	if len(lines) != 2 {
		t.Fatalf("賣家與主題都命中時該有兩行，實得 %q", got)
	}
	if !strings.Contains(lines[0], "阿狗") || !strings.Contains(lines[1], "限量品出現了") {
		t.Errorf("盯人那行要在主題之前，實得 %q", got)
	}
}

func TestPostAlertUnwatchedSellerOnlyGetsTheTopicLine(t *testing.T) {
	p := store.Pending{SellerName: "阿狗"}
	got, _ := postAlert(rulesFor(false), p, "限量版出清")
	if strings.Contains(got, "阿狗") {
		t.Errorf("沒盯的賣家不該出現在提示行，實得 %q", got)
	}
	if !strings.Contains(got, "限量品出現了") {
		t.Errorf("主題提示還是要在，實得 %q", got)
	}
}

func TestPostAlertWatchedSellerCanSummonWithoutAKeyword(t *testing.T) {
	p := store.Pending{SellerName: "阿狗", SellerWatched: true, SellerSummon: true}
	if _, summon := postAlert(rulesFor(false), p, "隨便賣點東西"); !summon {
		t.Error("盯著又開了 summon 的賣家，發文就該叫比價 bot")
	}
}

func TestPostAlertWatchedSellerWithoutSummonStaysQuiet(t *testing.T) {
	p := store.Pending{SellerName: "阿狗", SellerWatched: true}
	if _, summon := postAlert(rulesFor(false), p, "隨便賣點東西"); summon {
		t.Error("只盯著、沒開 summon 的賣家不該叫 bot：叫一次就是一次模型額度")
	}
}

func TestPostAlertSummonColumnDoesNothingWithoutWatching(t *testing.T) {
	p := store.Pending{SellerName: "阿狗", SellerSummon: true}
	if _, summon := postAlert(rulesFor(false), p, "隨便賣點東西"); summon {
		t.Error("沒在盯的賣家，summon 欄位不該單獨生效")
	}
}

func TestPostAlertKeywordSummonStillWorksForWatchedSellers(t *testing.T) {
	p := store.Pending{SellerName: "阿狗", SellerWatched: true}
	if _, summon := postAlert(rulesFor(true), p, "限量版出清"); !summon {
		t.Error("盯人不該蓋掉主題本來就會叫 bot 的行為")
	}
}

func TestPostAlertNeverSummonsOnWantedPosts(t *testing.T) {
	p := store.Pending{SellerName: "阿狗", SellerWatched: true, SellerSummon: true, Status: "wanted"}
	got, summon := postAlert(rulesFor(true), p, "限量版徵求")
	if summon {
		t.Error("徵求文不是購買機會，不該叫比價 bot")
	}
	if !strings.Contains(got, "阿狗") {
		t.Errorf("不叫 bot 不代表不提示，實得 %q", got)
	}
}

func TestPostAlertNeverSummonsForMutedSellers(t *testing.T) {
	p := store.Pending{SellerName: "阿狗", Muted: true}
	if _, summon := postAlert(rulesFor(true), p, "限量版出清"); summon {
		t.Error("靜音賣家不該叫比價 bot")
	}
}

func TestAllowLetsWatchedSellersThroughTheTopicFilter(t *testing.T) {
	f := keyword.NewFilter([]string{"顏料", "噴筆"})
	send, decided := allow(f, "出清一批絕版品", false, true)
	if !send || !decided {
		t.Error("盯著的賣家不該被社團主題過濾擋掉：被擋掉只會看起來像他沒發文")
	}
}
