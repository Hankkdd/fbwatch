package myship

import (
	"context"
	"io"
	"net/http"
	"strings"
	"testing"

	"fbwatch/internal/storetest"
	"fbwatch/internal/watch"
	"fbwatch/internal/watch/watchtest"
)

// 從抓頁面到標記已通知，整段接真的 Postgres。
func TestSourceContract(t *testing.T) {
	st, pool := storetest.New(t)
	ctx := context.Background()
	if err := (&shopStore{st}).AddShop(ctx, "GMTEST", "測試賣場", ""); err != nil {
		t.Fatal(err)
	}
	src := New(st)
	page := openPage(t)
	src.fetcher.HTTP = &http.Client{Transport: roundTrip(func(*http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(page))}, nil
	})}
	// 沒有 Discord，跑一輪就只抓不送
	w := watch.New(nil, "", watch.Named{Name: "賣貨便", Source: src})
	fetch := func() {
		t.Helper()
		if err := w.Run(ctx); err != nil {
			t.Fatal(err)
		}
	}

	fetch()
	if got, err := src.Pending(ctx, 100); err != nil || len(got) != 0 {
		t.Fatalf("首次只建基準、不通知，實得 %+v, %v", got, err)
	}
	// 改掉上一輪的價格，下一輪每件都是改價
	if _, err := pool.Exec(ctx, `UPDATE shop_items SET price = 1`); err != nil {
		t.Fatal(err)
	}
	fetch()
	watchtest.Run(t, src)
}
