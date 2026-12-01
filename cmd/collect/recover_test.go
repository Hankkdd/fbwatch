package main

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"fbwatch/internal/browser"
)

// scriptedProbe 依序回傳預先排好的狀態，排完之後一直回傳最後一個。
type scriptedProbe struct {
	mu    sync.Mutex
	steps []probeStep
	calls int
}

type probeStep struct {
	s   browser.LoginState
	err error
}

func (p *scriptedProbe) probe() (browser.LoginState, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	i := p.calls
	if i >= len(p.steps) {
		i = len(p.steps) - 1
	}
	p.calls++
	return p.steps[i].s, p.steps[i].err
}

var (
	atHalt   = browser.LoginState{LoggedIn: true, Mark: "halt"} // 熔斷當下：cookie 還在
	relogged = browser.LoginState{LoggedIn: true, Mark: "new-session"}
)

func steps(ss ...browser.LoginState) []probeStep {
	var out []probeStep
	for _, s := range ss {
		out = append(out, probeStep{s: s})
	}
	return out
}

func wait(t *testing.T, p *scriptedProbe, budget time.Duration) error {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), budget)
	defer cancel()
	return waitForRelogin(ctx, p.probe, time.Millisecond, 2)
}

func TestReloginResumesAfterChangeSettles(t *testing.T) {
	p := &scriptedProbe{steps: steps(atHalt, relogged)}
	if err := wait(t, p, time.Second); err != nil {
		t.Fatalf("重新登入後應該恢復：%v", err)
	}
	// 基準 1 次 + 看到變化 1 次 + 穩定 1 次
	if p.calls < 3 {
		t.Errorf("只看了 %d 次就恢復，沒等穩定", p.calls)
	}
}

// 這是整個機制最重要的一條：沒人動過就永遠不恢復。
// 熔斷當下 cookie 還在，只看「有沒有登入」會在 30 秒後自己重試。
func TestReloginNeverResumesWithoutAChange(t *testing.T) {
	p := &scriptedProbe{steps: steps(atHalt)}
	if err := wait(t, p, 50*time.Millisecond); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("沒有任何變化卻恢復了：%v", err)
	}
}

func TestReloginWaitsWhileStillBlockedOrLoggedOut(t *testing.T) {
	for name, s := range map[string]browser.LoginState{
		"分頁還停在 checkpoint": {LoggedIn: true, Blocked: true, Mark: "on-checkpoint"},
		"還沒登入":             {LoggedIn: false, Mark: "logged-out"},
	} {
		t.Run(name, func(t *testing.T) {
			p := &scriptedProbe{steps: steps(atHalt, s)}
			if err := wait(t, p, 50*time.Millisecond); !errors.Is(err, context.DeadlineExceeded) {
				t.Fatalf("還沒處理完就恢復了：%v", err)
			}
		})
	}
}

// 人還在點來點去，每次看都不一樣，就不要搶著開頁面。
func TestReloginWaitsForThePersonToStop(t *testing.T) {
	a := browser.LoginState{LoggedIn: true, Mark: "a"}
	b := browser.LoginState{LoggedIn: true, Mark: "b"}
	p := &scriptedProbe{steps: steps(atHalt, a, b, a, b, relogged, relogged)}
	if err := wait(t, p, time.Second); err != nil {
		t.Fatalf("停手之後應該恢復：%v", err)
	}
	if p.calls < 7 {
		t.Errorf("第 %d 次就恢復，狀態還在變", p.calls)
	}
}

// 熔斷當下讀不到 Chrome，就沒有「有人動過」的基準。不能把第一次讀到的當成變化。
func TestReloginNeedsABaselineFirst(t *testing.T) {
	p := &scriptedProbe{steps: []probeStep{
		{err: errors.New("cdp 沒回應")},
		{s: atHalt}, // 這才是基準
	}}
	if err := wait(t, p, 50*time.Millisecond); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("基準之後沒有任何變化卻恢復了：%v", err)
	}
}

func TestReloginSurvivesProbeErrors(t *testing.T) {
	p := &scriptedProbe{steps: []probeStep{
		{s: atHalt}, {err: errors.New("暫時讀不到")}, {s: relogged}, {s: relogged},
	}}
	if err := wait(t, p, time.Second); err != nil {
		t.Fatalf("讀取失敗過後應該還是能恢復：%v", err)
	}
}

func TestNoVNCURL(t *testing.T) {
	env := func(m map[string]string) func(string) string { return func(k string) string { return m[k] } }
	cases := []struct {
		name string
		env  map[string]string
		want string
	}{
		{"由 BIND_IP 組出來", map[string]string{"BIND_IP": "100.64.0.1"}, "http://100.64.0.1:6080/vnc.html?autoconnect=1&resize=scale"},
		{"帶自訂埠", map[string]string{"BIND_IP": "100.64.0.1", "NOVNC_PORT": "16080"}, "http://100.64.0.1:16080/vnc.html?autoconnect=1&resize=scale"},
		{"明確覆寫", map[string]string{"BIND_IP": "100.64.0.1", "FBWATCH_NOVNC_URL": "http://box.tailnet.ts.net:6080/vnc.html"}, "http://box.tailnet.ts.net:6080/vnc.html"},
		{"什麼都沒設", map[string]string{}, ""},
	}
	for _, tc := range cases {
		if got := novncURL(env(tc.env)); got != tc.want {
			t.Errorf("%s: got %q, want %q", tc.name, got, tc.want)
		}
	}
}

func TestHaltMessageLinksNoVNCAndDropsRestart(t *testing.T) {
	msg := haltMessage("登入態失效", "http://100.64.0.1:6080/vnc.html")
	if !strings.Contains(msg, "http://100.64.0.1:6080/vnc.html") {
		t.Errorf("告警要附 noVNC 網址：%s", msg)
	}
	if strings.Contains(msg, "重啟") && !strings.Contains(msg, "不用重啟") {
		t.Errorf("恢復不再需要重啟，告警不該叫人重啟：%s", msg)
	}
	if m := haltMessage("x", ""); strings.Contains(m, "（）") {
		t.Errorf("沒有網址時不要留空括號：%s", m)
	}
}
