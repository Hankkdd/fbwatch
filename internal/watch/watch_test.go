package watch_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"fbwatch/internal/notify"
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

type message struct {
	Content         string
	Embeds          []notify.Embed
	AllowedMentions struct{ Users []string } `json:"allowed_mentions"`
}

// discord 收下訊息；內容含 reject 的回 500。
func discord(t *testing.T, reject string) (*notify.Discord, *[]message) {
	t.Helper()
	var mu sync.Mutex // 各來源同時送
	var got []message
	srv := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		var m message
		if err := json.NewDecoder(r.Body).Decode(&m); err != nil {
			t.Errorf("Discord 收到的不是 JSON: %v", err)
		}
		if reject != "" && strings.Contains(m.Content, reject) {
			rw.WriteHeader(http.StatusInternalServerError)
			return
		}
		mu.Lock()
		defer mu.Unlock()
		got = append(got, m)
		rw.WriteHeader(http.StatusNoContent)
	}))
	t.Cleanup(srv.Close)
	return notify.NewDiscord(srv.URL), &got
}

// 送到一半失敗時，只有真的送出的才能標記，後面的留到下一輪。
func TestRunMarksOnlyWhatWasSent(t *testing.T) {
	t.Parallel()
	dc, got := discord(t, "壞的")
	src := &fakeSource{pending: []watch.Notification{
		{ID: 1, Text: "好的", Card: notify.Embed{Title: "卡片"}, Summon: true},
		{ID: 2, Text: "壞的"},
		{ID: 3, Text: "後面的"},
	}}
	if err := watch.New(dc, "42", watch.Named{Name: "甲", Source: src}).Run(context.Background()); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(src.marked, []int64{1}) {
		t.Errorf("該只標記第 1 則，實得 %v", src.marked)
	}
	if len(*got) != 1 {
		t.Fatalf("失敗後不該繼續送，實得 %+v", *got)
	}
	m := (*got)[0]
	if m.Content != notify.WithMention("好的", "42") || !reflect.DeepEqual(m.AllowedMentions.Users, []string{"42"}) {
		t.Errorf("該召喚 42，實得 %+v", m)
	}
	if len(m.Embeds) != 1 || m.Embeds[0].Title != "卡片" {
		t.Errorf("卡片沒帶上，實得 %+v", m.Embeds)
	}
}

func TestRunWithoutSummon(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		summonID string
		summon   bool
	}{"沒設召喚對象": {"", true}, "這則不值得叫": {"42", false}} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			dc, got := discord(t, "")
			src := &fakeSource{pending: []watch.Notification{{ID: 1, Text: "內容", Summon: c.summon}}}
			if err := watch.New(dc, c.summonID, watch.Named{Name: "甲", Source: src}).Run(context.Background()); err != nil {
				t.Fatal(err)
			}
			if len(*got) != 1 || (*got)[0].Content != "內容" || len((*got)[0].AllowedMentions.Users) != 0 {
				t.Errorf("不該召喚任何人，實得 %+v", *got)
			}
		})
	}
}

// 沒設通知管道時不能標記，設好之後才送得出去。
func TestRunWithoutDiscordKeepsPending(t *testing.T) {
	src := &fakeSource{pending: []watch.Notification{{ID: 1, Text: "內容"}}}
	if err := watch.New(notify.NewDiscord(""), "", watch.Named{Name: "甲", Source: src}).Run(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(src.marked) != 0 {
		t.Errorf("沒送出就不該標記，實得 %v", src.marked)
	}
}

// 抓取失敗的來源這輪不送，也不拖累其他來源；兩個來源的同名對象各算各的。
func TestRunIsolatesSources(t *testing.T) {
	t.Parallel()
	dc, got := discord(t, "")
	failing := func(ctx context.Context, r *watch.Reporter) error {
		r.Fail(ctx, "同名", 2, "連續失敗")
		return nil
	}
	broken := &fakeSource{
		fetch:   func(context.Context, *watch.Reporter) error { return errors.New("斷線") },
		pending: []watch.Notification{{ID: 1, Text: "不該送"}},
	}
	a, b := &fakeSource{fetch: failing}, &fakeSource{fetch: failing}
	w := watch.New(dc, "", watch.Named{Name: "壞", Source: broken},
		watch.Named{Name: "甲", Source: a}, watch.Named{Name: "乙", Source: b})

	for round, want := range []int{0, 2, 2} { // 第二輪兩個來源各告警一次，之後不重複
		if err := w.Run(context.Background()); err == nil || err.Error() != "壞抓取失敗: 斷線" {
			t.Fatalf("該回報是哪個來源失敗，實得 %v", err)
		}
		if len(*got) != want {
			t.Fatalf("第 %d 輪後該有 %d 則告警，實得 %+v", round+1, want, *got)
		}
	}
	if len(broken.marked) != 0 {
		t.Errorf("抓取失敗的來源不該標記，實得 %v", broken.marked)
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
		w := watch.New(nil, "", watch.Named{Name: "卡住", Source: stuck}, watch.Named{Name: "正常", Source: healthy})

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
