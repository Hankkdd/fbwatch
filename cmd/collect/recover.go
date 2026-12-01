package main

import (
	"context"
	"fmt"
	"log"
	"time"

	"fbwatch/internal/browser"
)

// 熔斷後多久看一次本機 Chrome，以及看到變化後要穩定幾次才恢復。
// 30 秒 × 2 次：人登入完、停手大約一分鐘就恢復；還在點來點去的時候不會搶著開頁面。
const (
	reloginEvery  = 30 * time.Second
	reloginSettle = 2
)

// waitForRelogin 在熔斷後等人處理完。回傳 nil 代表可以再試一輪。
//
// 判準是「跟熔斷當下比，有人動過，而且現在看起來登入好了」：
//   - 有 c_user cookie
//   - 沒有分頁停在登入頁或 checkpoint
//   - 登入 cookie 或分頁網址跟熔斷當下不一樣（改密碼重登會換 xs；完成驗證會換網址）
//   - 上面這個狀態連續 settle 次沒再變
//
// 「有人動過」這條是重點：沒有它，熔斷當下 cookie 還在、分頁也關掉了，
// 30 秒後就會自己恢復，等於每 30 秒重試一次 —— 正是熔斷要避免的事。
// 恢復後那一輪若又失敗，會重新熔斷、重新取快照，要人再動一次才會再試。
//
// 全程只問本機 Chrome，FB 收不到任何請求。
func waitForRelogin(ctx context.Context, probe func() (browser.LoginState, error), every time.Duration, settle int) error {
	t := time.NewTicker(every)
	defer t.Stop()

	base, err := probe()
	for err != nil { // 沒有基準就沒辦法判斷「有人動過」，一定要先拿到
		log.Printf("熔斷：讀不到 Chrome 的登入狀態，稍後再試：%v", err)
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-t.C:
		}
		base, err = probe()
	}

	var cand string
	seen := 0
	failing := false
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-t.C:
		}
		s, err := probe()
		if err != nil {
			if !failing { // 只記第一次，Chrome 掛著的時候不要每 30 秒洗一行
				log.Printf("熔斷：讀不到 Chrome 的登入狀態：%v", err)
			}
			failing, cand, seen = true, "", 0
			continue
		}
		failing = false
		if !s.LoggedIn || s.Blocked || s.Mark == base.Mark {
			cand, seen = "", 0
			continue
		}
		if s.Mark != cand {
			cand, seen = s.Mark, 1
			continue
		}
		seen++
		if seen >= settle {
			return nil
		}
	}
}

// novncURL 是告警裡給人點的 noVNC 網址。手機上也能開，前提是手機有連 Tailscale。
//
// .env 整份會進容器，BIND_IP / NOVNC_PORT 本來就在環境變數裡，不必另外設定；
// 要指向別的位址（例如 MagicDNS 名稱）再用 FBWATCH_NOVNC_URL 覆寫。
// resize=scale 讓整個 Chrome 視窗縮進手機螢幕，不用左右拖。
func novncURL(getenv func(string) string) string {
	if u := getenv("FBWATCH_NOVNC_URL"); u != "" {
		return u
	}
	ip := getenv("BIND_IP")
	if ip == "" {
		return ""
	}
	port := getenv("NOVNC_PORT")
	if port == "" {
		port = "6080"
	}
	return fmt.Sprintf("http://%s:%s/vnc.html?autoconnect=1&resize=scale", ip, port)
}

func haltMessage(reason, novnc string) string {
	where := "到 noVNC"
	if novnc != "" {
		where = "到 noVNC（" + novnc + "）"
	}
	return "⚠️ fbwatch 已熔斷並停止輪詢\n原因：" + reason + "\n" +
		where + "重新登入或完成驗證，弄好後停在 Facebook 首頁，" +
		"大約一分鐘內會自動恢復，不用重啟。"
}
