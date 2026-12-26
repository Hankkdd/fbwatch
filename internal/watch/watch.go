// Package watch 是所有輪詢來源共用的流程：跑一輪、累計失敗並告警、送出待通知的內容。
//
// 來源自己的抓取、資料表與訊息格式都在 internal/sources/<來源>，這裡不認得任何一個來源。
package watch

import (
	"context"
	"errors"
	"fmt"
	"log"
	"math/rand"
	"sync"
	"time"

	"fbwatch/internal/notify"
)

// maxPerRound 是每個來源一輪最多送幾則，剩下的留到下一輪。
const maxPerRound = 20

// roundTimeout 是一個來源跑一輪的上限。每個 HTTP 請求自帶 45 秒上限、Discord 15 秒，
// 正常一輪不到一分鐘；這個上限只是保證不會有哪個呼叫讓來源永遠卡住。
const roundTimeout = 10 * time.Minute

// Source 是一個輪詢來源。watchtest.Run 是每個來源都要通過的共用測試。
type Source interface {
	// Fetch 抓一次、跟上一輪比對，把變動存下來。個別對象的失敗與狀態改變交給 r，
	// 回傳錯誤代表這一輪做不下去，這個來源這輪就不送通知。
	// ctx 到期時要盡快返回，不然這個來源的下一輪開始不了。
	Fetch(ctx context.Context, r *Reporter) error
	// Pending 回傳最多 limit 則還沒標記的通知，依送出順序。
	Pending(ctx context.Context, limit int) ([]Notification, error)
	// MarkNotified 標記已送出。重複標記同一則沒有副作用。
	MarkNotified(ctx context.Context, ids []int64) error
}

// Notification 是一則待送的通知。
type Notification struct {
	ID     int64
	Text   string // 手機推播看到的文字
	Card   notify.Embed
	Summon bool // 值得叫比價 bot 來看
}

// Named 是登記用的來源，Name 用在日誌。
type Named struct {
	Name string
	Source
}

// Watcher 跨輪保留連續失敗計數，所以整個行程只建一個。
type Watcher struct {
	dc        *notify.Discord
	summonID  string
	sources   []Named
	reporters []*Reporter // 跟 sources 同順序；各來源分開計數，對象編號才不會互撞
	sending   sync.Mutex  // 各來源共用一個 webhook，輪流送才守得住它的速率限制
}

// New 建立 Watcher。summonID 是比價 bot 的 Discord 使用者 ID，空字串代表不召喚。
func New(dc *notify.Discord, summonID string, sources ...Named) *Watcher {
	w := &Watcher{dc: dc, summonID: summonID, sources: sources}
	for range sources {
		w.reporters = append(w.reporters, &Reporter{dc: dc, fails: NewFailures()})
	}
	return w
}

// Run 讓每個來源同時各跑一輪，全部跑完才返回。一個來源失敗或卡住不影響其他來源。
func (w *Watcher) Run(ctx context.Context) error {
	errs := make([]error, len(w.sources))
	w.each(func(i int) { errs[i] = w.round(ctx, i) })
	return errors.Join(errs...)
}

// Loop 讓每個來源照自己的步調一直跑，直到 ctx 結束。
// 來源之間不互等：一個來源跑得久，其他來源照樣準時開始下一輪。
func (w *Watcher) Loop(ctx context.Context, interval time.Duration) {
	w.each(func(i int) {
		for {
			if err := w.round(ctx, i); err != nil {
				log.Print(err)
			}
			select {
			case <-ctx.Done():
				return
			case <-time.After(jitter(interval)):
			}
		}
	})
}

// each 替每個來源各開一個 goroutine 執行 f，等全部結束。
func (w *Watcher) each(f func(i int)) {
	var wg sync.WaitGroup
	for i := range w.sources {
		wg.Go(func() { f(i) })
	}
	wg.Wait()
}

// round 讓第 i 個來源跑一輪，時間上限各算各的。
func (w *Watcher) round(ctx context.Context, i int) error {
	ctx, cancel := context.WithTimeout(ctx, roundTimeout)
	defer cancel()
	s := w.sources[i]
	err := s.Fetch(ctx, w.reporters[i])
	if err == nil {
		err = w.send(ctx, s)
	}
	if err != nil {
		return fmt.Errorf("%s抓取失敗: %w", s.Name, err)
	}
	return nil
}

// jitter 讓間隔在 ±20% 之間浮動，避免每次都在同一秒打對方的站。
func jitter(d time.Duration) time.Duration {
	span := int64(d) * 2 / 5
	return d - time.Duration(span/2) + time.Duration(rand.Int63n(span+1))
}

func (w *Watcher) send(ctx context.Context, s Named) error {
	if !w.dc.Enabled() {
		return nil
	}
	pending, err := s.Pending(ctx, maxPerRound)
	if err != nil {
		return err
	}

	var sent []int64
	for _, n := range pending {
		msg, summon := n.Text, ""
		if w.summonID != "" && n.Summon {
			summon = w.summonID
			msg = notify.WithMention(msg, w.summonID)
		}
		if err := w.post(ctx, msg, n.Card, summon); err != nil {
			log.Printf("%s通知送出失敗: %v", s.Name, err)
			break
		}
		sent = append(sent, n.ID)
	}
	if len(sent) == 0 {
		return nil
	}
	log.Printf("%s已通知 %d 筆", s.Name, len(sent))
	return s.MarkNotified(ctx, sent)
}

// post 送出一則後停一秒再放下一則，因為 Discord webhook 有速率限制。
func (w *Watcher) post(ctx context.Context, msg string, card notify.Embed, summonID string) error {
	w.sending.Lock()
	defer w.sending.Unlock()
	if err := w.dc.SendEmbedMentioning(ctx, msg, card, summonID); err != nil {
		return err
	}
	time.Sleep(time.Second)
	return nil
}

// Reporter 讓來源在抓取途中回報狀況，要告警的當下就送出。
type Reporter struct {
	dc    *notify.Discord
	fails *Failures
}

// OK 把這個對象的連續失敗歸零。
func (r *Reporter) OK(id string) { r.fails.OK(id) }

// Fail 累計一次失敗，連續滿 after 次時送出 msg。
func (r *Reporter) Fail(ctx context.Context, id string, after int, msg string) {
	if r.fails.Fail(id, after) {
		r.Notice(ctx, msg)
	}
}

// Notice 立刻送出一則訊息。送不出去只記日誌。
func (r *Reporter) Notice(ctx context.Context, msg string) {
	log.Print(msg)
	if !r.dc.Enabled() {
		return
	}
	if err := r.dc.Send(ctx, msg); err != nil {
		log.Printf("告警送出失敗: %v", err)
	}
}
