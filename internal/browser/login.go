package browser

import (
	"crypto/sha256"
	"encoding/hex"
	"sort"
	"strings"

	"github.com/go-rod/rod"
	"github.com/go-rod/rod/lib/proto"
)

// LoginState 是熔斷後判斷「人處理完了沒」用的快照。
type LoginState struct {
	LoggedIn bool // 有 facebook.com 的 c_user cookie
	Blocked  bool // 有分頁停在登入頁或 checkpoint
	// Mark 是登入 cookie 與所有分頁網址的雜湊。只用來比較前後有沒有變，
	// 所以存雜湊不存值：cookie 值等於登入憑證，不該出現在記憶體以外的任何地方。
	Mark string
}

// ProbeLogin 只問本機 Chrome：讀 cookie、列分頁。不開頁面、不導航，FB 收不到任何請求。
// 熔斷之後唯一能做的事就是這個 —— 再開一次 FB 頁面正是熔斷要避免的。
func ProbeLogin(b *rod.Browser) (LoginState, error) {
	c := b.Timeout(CallTimeout)
	defer c.CancelTimeout()
	cookies, err := proto.StorageGetCookies{}.Call(c)
	if err != nil {
		return LoginState{}, err
	}
	targets, err := proto.TargetGetTargets{}.Call(c)
	if err != nil {
		return LoginState{}, err
	}
	var urls []string
	for _, t := range targets.TargetInfos {
		if t.Type == proto.TargetTargetInfoTypePage {
			urls = append(urls, t.URL)
		}
	}
	return loginState(cookies.Cookies, urls), nil
}

func loginState(cookies []*proto.NetworkCookie, urls []string) LoginState {
	h := sha256.New()
	var s LoginState
	for _, ck := range cookies {
		if !strings.HasSuffix(ck.Domain, "facebook.com") {
			continue
		}
		switch ck.Name {
		case "c_user":
			s.LoggedIn = ck.Value != ""
			h.Write([]byte("c_user=" + ck.Value + "\n"))
		case "xs": // 每次登入都會換，改密碼重登、完成驗證都會變
			h.Write([]byte("xs=" + ck.Value + "\n"))
		}
	}
	sorted := append([]string(nil), urls...)
	sort.Strings(sorted)
	for _, u := range sorted {
		if strings.Contains(u, "facebook.com/login") || strings.Contains(u, "facebook.com/checkpoint") {
			s.Blocked = true
		}
		h.Write([]byte("url=" + u + "\n"))
	}
	s.Mark = hex.EncodeToString(h.Sum(nil))
	return s
}
