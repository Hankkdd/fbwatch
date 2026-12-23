package shopwatch

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"fbwatch/internal/keyword"
	"fbwatch/internal/myship"
	"fbwatch/internal/notify"
	"fbwatch/internal/store"
)

const offlinePage = "訊息代碼: 0102M1 此賣場已由賣家自行下架"

// fakeStore 只記住下架狀態與同步次數，其餘都是空的。
type fakeStore struct {
	shop     store.Shop
	enabled  bool
	synced   int
	writeErr error
}

func (f *fakeStore) EnabledShops(context.Context) ([]store.Shop, error) {
	if !f.enabled {
		return nil, nil
	}
	return []store.Shop{f.shop}, nil
}

func (f *fakeStore) MarkShopOffline(_ context.Context, _ string, at time.Time) error {
	if f.writeErr == nil {
		f.shop.OfflineSince = &at
	}
	return f.writeErr
}

func (f *fakeStore) MarkShopOnline(context.Context, string) error {
	if f.writeErr == nil {
		f.shop.OfflineSince = nil
	}
	return f.writeErr
}

func (f *fakeStore) SyncShopItems(context.Context, string, []myship.Item, time.Time) (int, bool, error) {
	f.synced++
	return 0, false, nil
}

func (f *fakeStore) PendingShopEvents(context.Context, int) ([]store.ShopEvent, error) {
	return nil, nil
}
func (f *fakeStore) MarkShopEventsNotified(context.Context, []int64, time.Time) error { return nil }
func (f *fakeStore) MarkAllShopEventsNotified(context.Context, string, time.Time) error {
	return nil
}
func (f *fakeStore) EnabledKeywords(context.Context) ([]keyword.Rule, error) { return nil, nil }
func (f *fakeStore) RecordPoll(context.Context, string, time.Time, int, int, time.Duration, error) error {
	return nil
}

type roundTrip func(*http.Request) (*http.Response, error)

func (f roundTrip) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

// harness 是假的賣貨便、假的 Discord 與可以快轉的時鐘。
type harness struct {
	t       *testing.T
	w       *Watcher
	st      *fakeStore
	page    string
	clock   time.Time
	fetches int
	sent    []string
}

func newHarness(t *testing.T) *harness {
	t.Helper()
	h := &harness{
		t:     t,
		st:    &fakeStore{shop: store.Shop{ID: "GMTEST", Name: "測試賣場"}, enabled: true},
		clock: time.Date(2026, 12, 18, 2, 53, 0, 0, time.UTC),
	}
	discord := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		var m struct{ Content string }
		if err := json.NewDecoder(r.Body).Decode(&m); err != nil {
			t.Errorf("Discord 收到的不是 JSON: %v", err)
		}
		h.sent = append(h.sent, m.Content)
		rw.WriteHeader(http.StatusNoContent)
	}))
	t.Cleanup(discord.Close)

	h.w = newWatcher(h.st, notify.NewDiscord(discord.URL), "")
	h.w.now = func() time.Time { return h.clock }
	h.w.fetcher.HTTP = &http.Client{Transport: roundTrip(func(*http.Request) (*http.Response, error) {
		h.fetches++
		return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(h.page))}, nil
	})}
	return h
}

// round 快轉 d 之後跑一輪。
func (h *harness) round(d time.Duration) {
	h.t.Helper()
	h.clock = h.clock.Add(d)
	if err := h.w.Run(context.Background()); err != nil {
		h.t.Fatal(err)
	}
}

func openPage(t *testing.T) string {
	t.Helper()
	b, err := os.ReadFile("../myship/testdata/shop.html")
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// 2026-12-16 與 12-18 真的發生過：賣家暫時關店，追蹤就永遠停了，
// 重新上架後五天多沒有人知道。
func TestOfflineShopResumesWhenSellerReopens(t *testing.T) {
	h := newHarness(t)
	h.page = offlinePage
	h.round(0)
	if h.st.shop.OfflineSince == nil {
		t.Fatal("下架後沒有記下時間")
	}
	if len(h.sent) != 1 || !strings.Contains(h.sent[0], "已被賣家下架") {
		t.Fatalf("下架該通知一次，實得 %q", h.sent)
	}

	// 還沒重新上架：回去看，但不重複通知
	h.round(OfflineRecheck)
	if h.fetches != 2 || len(h.sent) != 1 {
		t.Fatalf("該回去看一次且不再通知，實得抓取 %d 次、通知 %q", h.fetches, h.sent)
	}

	h.page = openPage(t)
	h.round(OfflineRecheck)
	if h.st.shop.OfflineSince != nil || h.st.synced != 1 {
		t.Fatalf("重新上架後該恢復並同步商品，實得 %+v 同步 %d 次", h.st.shop, h.st.synced)
	}
	if len(h.sent) != 2 || !strings.Contains(h.sent[1], "重新上架") || !strings.Contains(h.sent[1], "1 小時 0 分鐘") {
		t.Fatalf("恢復該通知一次並寫下架多久，實得 %q", h.sent)
	}

	// 恢復後回到每輪都抓，不再通知
	h.round(3 * time.Minute)
	if h.st.synced != 2 || len(h.sent) != 2 {
		t.Fatalf("恢復後該照常輪詢，實得同步 %d 次、通知 %q", h.st.synced, h.sent)
	}
}

func TestOfflineShopIsNotPolledEveryRound(t *testing.T) {
	h := newHarness(t)
	h.page = offlinePage
	h.round(0)
	for i := 0; i < 9; i++ {
		h.round(3 * time.Minute) // 累計 27 分鐘
	}
	if h.fetches != 1 {
		t.Fatalf("30 分鐘內不該再抓，實得 %d 次", h.fetches)
	}
	h.round(3 * time.Minute)
	if h.fetches != 2 {
		t.Fatalf("滿 30 分鐘該抓一次，實得 %d 次", h.fetches)
	}
}

// enabled 是使用者的決定。手動關掉的賣場就算下架過，也不能自己打開。
func TestDisabledShopStaysOff(t *testing.T) {
	h := newHarness(t)
	h.page = offlinePage
	h.round(0)
	h.st.enabled = false
	h.page = openPage(t)
	h.round(24 * time.Hour)
	if h.fetches != 1 || h.st.synced != 0 {
		t.Fatalf("關掉的賣場不該再抓，實得抓取 %d 次、同步 %d 次", h.fetches, h.st.synced)
	}
}

// 站台維護頁或版型錯誤不是「重新上架」。
func TestOfflineShopStaysOfflineOnOtherErrors(t *testing.T) {
	h := newHarness(t)
	h.page = offlinePage
	h.round(0)
	h.page = "系統維護中"
	h.round(OfflineRecheck)
	if h.st.shop.OfflineSince == nil || len(h.sent) != 1 {
		t.Fatalf("解析不出商品時該維持下架，實得 %+v 通知 %q", h.st.shop, h.sent)
	}
}

// 狀態寫不進去就不通知，下一輪再試。否則每輪都會重複同一則。
func TestStateWriteFailureRetriesNextRound(t *testing.T) {
	h := newHarness(t)
	h.page = offlinePage
	h.st.writeErr = errors.New("資料庫斷線")
	h.round(0)
	if len(h.sent) != 0 {
		t.Fatalf("沒記下狀態不該通知，實得 %q", h.sent)
	}
	h.st.writeErr = nil
	h.round(3 * time.Minute)

	h.page = openPage(t)
	h.st.writeErr = errors.New("資料庫斷線")
	h.round(OfflineRecheck)
	if len(h.sent) != 1 || h.st.synced != 0 {
		t.Fatalf("恢復寫入失敗時不該通知或同步，實得 %q 同步 %d 次", h.sent, h.st.synced)
	}
	h.st.writeErr = nil
	h.round(3 * time.Minute)
	if len(h.sent) != 2 || h.st.synced != 1 {
		t.Fatalf("下一輪該補上恢復，實得 %q 同步 %d 次", h.sent, h.st.synced)
	}
}

func TestOfflineForReadsNaturally(t *testing.T) {
	for d, want := range map[time.Duration]string{
		31 * time.Minute:              "31 分鐘",
		90 * time.Minute:              "1 小時 30 分鐘",
		5*24*time.Hour + 16*time.Hour: "5 天 16 小時",
	} {
		if got := offlineFor(d); got != want {
			t.Errorf("%s: want %q, 實得 %q", d, want, got)
		}
	}
}
