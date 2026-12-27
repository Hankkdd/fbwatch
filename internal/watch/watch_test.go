package watch_test

import (
	"context"
	"errors"
	"reflect"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"fbwatch/internal/watch"
)

type fakeSource struct {
	fetch   func(context.Context, *watch.Reporter) error
	pending []watch.Notification
	marked  []int64
}

func (f *fakeSource) Fetch(ctx context.Context, r *watch.Reporter) error {
	if f.fetch == nil {
		return nil
	}
	return f.fetch(ctx, r)
}

func (f *fakeSource) Pending(context.Context, int) ([]watch.Notification, error) {
	return f.pending, nil
}

func (f *fakeSource) MarkNotified(_ context.Context, ids []int64) error {
	f.marked = append(f.marked, ids...)
	return nil
}

type fakeChannel struct {
	mu       sync.Mutex
	sent     []watch.Notification
	statuses []string
	reject   string
	disabled bool
}

func (f *fakeChannel) Enabled() bool { return !f.disabled }
func (f *fakeChannel) SendChange(_ context.Context, n watch.Notification) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if n.Title == f.reject {
		return errors.New("失敗")
	}
	f.sent = append(f.sent, n)
	return nil
}
func (f *fakeChannel) SendStatus(_ context.Context, msg string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.statuses = append(f.statuses, msg)
	return nil
}

func TestRunMarksOnlyWhatWasSent(t *testing.T) {
	dc := &fakeChannel{reject: "壞的"}
	src := &fakeSource{pending: []watch.Notification{{ID: 1, Title: "好的", Important: true}, {ID: 2, Title: "壞的"}, {ID: 3, Title: "後面的"}}}
	w := watch.New(dc, watch.Named{Name: "甲", Source: src})
	if err := w.Run(context.Background()); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(src.marked, []int64{1}) || len(dc.sent) != 1 || !dc.sent[0].Important {
		t.Fatalf("送出或標記錯誤: %+v %v", dc.sent, src.marked)
	}
	src.pending = src.pending[1:]
	dc.reject = ""
	if err := w.Run(context.Background()); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(src.marked, []int64{1, 2, 3}) {
		t.Fatalf("下一輪未重送: %v", src.marked)
	}
}
func TestRunWithoutChannelKeepsPending(t *testing.T) {
	src := &fakeSource{pending: []watch.Notification{{ID: 1, Title: "內容"}}}
	if err := watch.New(&fakeChannel{disabled: true}, watch.Named{Name: "甲", Source: src}).Run(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(src.marked) != 0 {
		t.Errorf("沒送出就不該標記: %v", src.marked)
	}
}
func TestRunIsolatesSources(t *testing.T) {
	dc := &fakeChannel{}
	failing := func(ctx context.Context, r *watch.Reporter) error {
		r.Fail(ctx, "同名", 2, "連續失敗")
		return nil
	}
	broken := &fakeSource{fetch: func(context.Context, *watch.Reporter) error { return errors.New("斷線") }, pending: []watch.Notification{{ID: 1, Title: "不該送"}}}
	w := watch.New(dc, watch.Named{Name: "壞", Source: broken}, watch.Named{Name: "甲", Source: &fakeSource{fetch: failing}}, watch.Named{Name: "乙", Source: &fakeSource{fetch: failing}})
	for _, want := range []int{0, 2, 2} {
		if err := w.Run(context.Background()); err == nil || err.Error() != "壞抓取失敗: 斷線" {
			t.Fatalf("錯誤不符: %v", err)
		}
		if len(dc.statuses) != want {
			t.Fatalf("告警數不符: %v", dc.statuses)
		}
	}
	if len(broken.marked) != 0 {
		t.Error("抓取失敗卻標記")
	}
}

// 一個來源卡到時間上限，其他來源照樣準時跑，也不會被一起取消。
func TestLoopStuckSourceDoesNotDelayOthers(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) { // 時間是假的，十分鐘瞬間過完
		var stuckFor time.Duration
		stuck := &fakeSource{fetch: func(ctx context.Context, _ *watch.Reporter) error {
			start := time.Now()
			<-ctx.Done()
			if stuckFor == 0 {
				stuckFor = time.Since(start)
			}
			return ctx.Err()
		}}
		rounds := 0
		healthy := &fakeSource{fetch: func(ctx context.Context, _ *watch.Reporter) error {
			time.Sleep(time.Second)
			if ctx.Err() == nil {
				rounds++
			}
			return nil
		}}
		ctx, cancel := context.WithTimeout(context.Background(), 9*time.Minute)
		defer cancel()
		w := watch.New(nil, watch.Named{Name: "卡住", Source: stuck}, watch.Named{Name: "正常", Source: healthy})

		w.Loop(ctx, time.Minute)
		if rounds < 7 { // 間隔最長 72 秒加上抓取 1 秒，9 分鐘至少 7 輪
			t.Errorf("另一個來源卡住時該照樣每分鐘跑一輪，9 分鐘只跑了 %d 輪", rounds)
		}

		stuckFor, rounds = 0, 0
		if err := w.Run(context.Background()); !errors.Is(err, context.DeadlineExceeded) {
			t.Errorf("卡住的來源該回報逾時，實得 %v", err)
		}
		if stuckFor != 10*time.Minute || rounds != 1 {
			t.Errorf("卡住的該在 10 分鐘被中止、正常的該跑完一輪，實得 %s、%d 輪", stuckFor, rounds)
		}
	})
}
