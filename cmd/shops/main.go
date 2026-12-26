// shops 輪詢 7-11 賣貨便的賣場，把上架、改價、完售等變動送到 Discord。
//
// 它原本是 collector 迴圈裡的一步，跟 FB 綁在一起：FB 熔斷等人重新登入時賣貨便跟著停，
// 輪詢節奏跟著 FB 的夜間暫停走，Chrome 起不來時連行程都起不來。
// 賣貨便是純 HTTP、不需要登入，沒有理由被 FB 帳號的狀態拖住，所以拆成獨立服務。
package main

import (
	"context"
	"flag"
	"log"
	"math/rand"
	"os"
	"os/signal"
	"syscall"
	"time"

	"fbwatch/internal/notify"
	"fbwatch/internal/sources/myship"
	"fbwatch/internal/store"
	"fbwatch/internal/watch"
)

// roundTimeout 是一輪的上限。每個 HTTP 請求自帶 45 秒上限、Discord 15 秒，
// 正常一輪不到一分鐘；這個上限只是保證不會有哪個呼叫讓迴圈永遠卡住。
const roundTimeout = 10 * time.Minute

func main() {
	dsn := flag.String("dsn", os.Getenv("FBWATCH_DSN"), "Postgres DSN")
	interval := flag.Duration("interval", envDuration("FBWATCH_SHOP_INTERVAL", 3*time.Minute), "兩輪之間的平均間隔，實際值上下浮動兩成")
	once := flag.Bool("once", false, "只跑一輪就結束")
	flag.Parse()

	if *dsn == "" {
		log.Fatal("需要 -dsn（或 FBWATCH_DSN）")
	}
	if *interval < 30*time.Second {
		log.Fatalf("間隔 %s 太短，至少 30 秒", *interval)
	}

	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()

	st, err := store.Open(ctx, *dsn)
	if err != nil {
		log.Fatal(err)
	}
	defer st.Close()
	// collector 也會跑同一套 migration，兩邊同時啟動時由 Migrate 內的鎖排隊。
	if err := st.Migrate(ctx); err != nil {
		log.Fatalf("migration 失敗: %v", err)
	}

	dc := notify.NewDiscord(os.Getenv("DISCORD_WEBHOOK_URL"))
	if !dc.Enabled() {
		log.Print("未設 DISCORD_WEBHOOK_URL，不會送出通知")
	}
	// 要跑的來源，一個一行。
	sources := []watch.Named{
		{Name: "賣貨便", Source: myship.New(st)},
	}
	w := watch.New(dc, os.Getenv("FBWATCH_SUMMON_USER_ID"), sources...)

	for _, s := range sources {
		log.Printf("%s輪詢間隔約 %s", s.Name, *interval)
	}
	for {
		rctx, rcancel := context.WithTimeout(ctx, roundTimeout)
		if err := w.Run(rctx); err != nil {
			log.Print(err)
		}
		rcancel()

		if *once {
			return
		}
		select {
		case <-ctx.Done():
			log.Print("收到結束訊號")
			return
		case <-time.After(jitter(*interval)):
		}
	}
}

// jitter 讓間隔在 ±20% 之間浮動，避免每次都在同一秒打對方的站。
func jitter(d time.Duration) time.Duration {
	span := int64(d) * 2 / 5
	return d - time.Duration(span/2) + time.Duration(rand.Int63n(span+1))
}

func envDuration(k string, def time.Duration) time.Duration {
	v := os.Getenv(k)
	if v == "" {
		return def
	}
	d, err := time.ParseDuration(v)
	if err != nil {
		log.Fatalf("%s=%q 不是合法的時間長度（例：3m、90s）", k, v)
	}
	return d
}
