package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"fbwatch/internal/notify"
	"fbwatch/internal/parse"
	"fbwatch/internal/store"
	"fbwatch/internal/storetest"
)

// sendEnv 是真的 Postgres 加上本機的假 webhook，絕不連到真的 Discord。
type sendEnv struct {
	t      *testing.T
	st     *store.Store
	db     *pgxpool.Pool
	router *notify.Router

	mu     sync.Mutex
	posts  []string // webhook 收到的內容，依序
	failOn string   // 內容含這段字就回 500
}

func newSendEnv(t *testing.T) *sendEnv {
	e := &sendEnv{t: t}
	e.st, e.db = storetest.New(t)
	if _, err := e.db.Exec(context.Background(), `INSERT INTO groups (id) VALUES ('11'), ('22')`); err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		var msg struct {
			Content string `json:"content"`
		}
		if err := json.Unmarshal(b, &msg); err != nil {
			t.Errorf("webhook 收到看不懂的內容: %v", err)
		}
		e.mu.Lock()
		defer e.mu.Unlock()
		if e.failOn != "" && strings.Contains(msg.Content, e.failOn) {
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		e.posts = append(e.posts, msg.Content)
		fmt.Fprintf(w, `{"id":"%d","channel_id":"1"}`, len(e.posts))
	}))
	t.Cleanup(srv.Close)
	e.router = notify.NewRouter(notify.NewDiscord(srv.URL), func(string) string { return "" })
	return e
}

var baseTime = time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)

// add 寫入一則還沒通知、也還沒補抓內文的貼文。n 決定先後，也是貼文 ID。
func (e *sendEnv) add(n int, group, seller, feed string) string {
	e.t.Helper()
	id := fmt.Sprintf("post-%d", n)
	if _, err := e.st.Upsert(context.Background(), group, parse.Listing{
		ID: id, SellerID: seller, Text: feed, Price: -1, NTTag: -1, Status: parse.StatusSelling,
		Permalink: fmt.Sprintf("https://www.facebook.com/groups/%s/posts/%d/", group, n),
	}, baseTime.Add(time.Duration(n)*time.Second)); err != nil {
		e.t.Fatal(err)
	}
	return id
}

func (e *sendEnv) body(id, text string) {
	e.t.Helper()
	if err := e.st.UpdateBody(context.Background(), id, parse.Detail{Description: text, CreatedAt: baseTime}); err != nil {
		e.t.Fatal(err)
	}
}

func (e *sendEnv) send() error {
	e.t.Helper()
	return sendPending(context.Background(), e.st, e.router)
}

func (e *sendEnv) mustSend(want int) {
	e.t.Helper()
	if err := e.send(); err != nil {
		e.t.Fatal(err)
	}
	e.wantPosts(want)
}

func (e *sendEnv) wantPosts(want int) {
	e.t.Helper()
	e.mu.Lock()
	defer e.mu.Unlock()
	if len(e.posts) != want {
		e.t.Fatalf("webhook 應累計收到 %d 則，實得 %d：%q", want, len(e.posts), e.posts)
	}
}

func (e *sendEnv) state(id string) (notified bool, duplicateOf string) {
	e.t.Helper()
	if err := e.db.QueryRow(context.Background(),
		`SELECT notified_at IS NOT NULL, COALESCE(duplicate_of, '') FROM listings WHERE id = $1`,
		id).Scan(&notified, &duplicateOf); err != nil {
		e.t.Fatal(err)
	}
	return notified, duplicateOf
}

const feedText = "出售測試用商品一批，狀況良好……"

// 同一個賣家貼到兩個社團，兩則落在同一批、內文都還沒補到。
// 以前整批結束才寫 notified_at，第二則查不到第一則，兩則都送出去。
func TestSameBatchCrossPostIsHeldThenSuppressed(t *testing.T) {
	e := newSendEnv(t)
	a := e.add(1, "11", "s1", feedText)
	b := e.add(2, "22", "s1", feedText)

	e.mustSend(1)
	if n, _ := e.state(a); !n {
		t.Error("第一則送出後要立刻標記")
	}
	if n, _ := e.state(b); n {
		t.Error("第二則還判不準，要先留在佇列裡")
	}

	// 只補到一邊還是不能定案
	e.body(b, "出售測試用商品一批，狀況良好，完整說明在這裡")
	e.mustSend(1)

	e.body(a, "出售測試用商品一批，狀況良好，完整說明在這裡")
	e.mustSend(1)
	if n, of := e.state(b); !n || of != a {
		t.Errorf("內文相同要標成 %s 的重複，實得 notified=%v of=%q", a, n, of)
	}
}

// 用模板發的兩件不同商品，feed 前綴一樣，補到內文後要放行。
func TestSameBatchHeldPostIsSentWhenBodiesDiffer(t *testing.T) {
	e := newSendEnv(t)
	a := e.add(1, "11", "s1", feedText)
	b := e.add(2, "22", "s1", feedText)
	e.mustSend(1)
	e.body(a, "出售測試用商品一批，這是第一件商品")
	e.body(b, "出售測試用商品一批，這是第二件商品")
	e.mustSend(2)
	if n, of := e.state(b); !n || of != "" {
		t.Errorf("notified=%v of=%q", n, of)
	}
}

// 補抓三次都失敗就不會再有更好的依據，不能永遠扣著。
func TestSameBatchHeldPostIsReleasedAfterBodyRetriesRunOut(t *testing.T) {
	e := newSendEnv(t)
	a := e.add(1, "11", "s1", feedText)
	b := e.add(2, "22", "s1", feedText)
	for attempt := 0; attempt < 3; attempt++ {
		e.mustSend(1)
		for _, id := range []string{a, b} {
			if err := e.st.RecordBodyAttempt(context.Background(), id); err != nil {
				t.Fatal(err)
			}
		}
	}
	e.mustSend(2)
	if n, _ := e.state(b); !n {
		t.Error("重試用盡後要送出")
	}
}

// 內文都已補到的兩則在同一批，第二則直接擋掉（原本由記憶體集合負責的情況）。
func TestSameBatchWithFinalBodiesIsSuppressed(t *testing.T) {
	e := newSendEnv(t)
	a := e.add(1, "11", "s1", "第一眼看到的文字甲，跟另一則不同")
	b := e.add(2, "22", "s1", "第一眼看到的文字乙，跟另一則不同")
	for _, id := range []string{a, b} {
		e.body(id, "出售測試用商品一批，完整說明在這裡")
	}
	e.mustSend(1)
	if n, of := e.state(b); !n || of != a {
		t.Errorf("notified=%v of=%q", n, of)
	}
}

// 中途送失敗：前面送出去的必須已經標記，不然下一輪會重送。
func TestSendFailureKeepsEarlierPostsMarked(t *testing.T) {
	e := newSendEnv(t)
	a := e.add(1, "11", "s1", "第一則測試貼文，會成功送出")
	b := e.add(2, "11", "s2", "第二則測試貼文，這則故意失敗")
	e.failOn = "故意失敗"
	e.mustSend(1)
	if n, _ := e.state(a); !n {
		t.Error("已送出的要標記")
	}
	if n, _ := e.state(b); n {
		t.Error("送失敗的不能標記")
	}
	e.failOn = ""
	e.mustSend(2)
}

// 標記寫不進資料庫：這一批要停手並回報錯誤，否則第二則查不到第一則，重複的也會送出去。
func TestMarkFailureStopsTheBatch(t *testing.T) {
	e := newSendEnv(t)
	e.add(1, "11", "s1", feedText)
	b := e.add(2, "22", "s1", feedText)
	if _, err := e.db.Exec(context.Background(), `
		CREATE FUNCTION refuse() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN RAISE 'refused'; END $$;
		CREATE TRIGGER refuse BEFORE UPDATE OF notified_at ON listings
		FOR EACH ROW WHEN (NEW.id = 'post-1') EXECUTE FUNCTION refuse()`); err != nil {
		t.Fatal(err)
	}
	if err := e.send(); err == nil || !strings.Contains(err.Error(), "post-1") {
		t.Errorf("要回報哪一則標記失敗，實得 %v", err)
	}
	e.wantPosts(1)
	if n, _ := e.state(b); n {
		t.Error("後面的不該被處理")
	}
}
