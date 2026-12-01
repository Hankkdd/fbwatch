package browser

import (
	"testing"

	"github.com/go-rod/rod/lib/proto"
)

func fbCookies(cUser, xs string) []*proto.NetworkCookie {
	var cs []*proto.NetworkCookie
	if cUser != "" {
		cs = append(cs, &proto.NetworkCookie{Name: "c_user", Value: cUser, Domain: ".facebook.com"})
	}
	if xs != "" {
		cs = append(cs, &proto.NetworkCookie{Name: "xs", Value: xs, Domain: ".facebook.com"})
	}
	return append(cs, &proto.NetworkCookie{Name: "xs", Value: "other-site", Domain: ".example.com"})
}

func TestLoginStateLoggedInNeedsCUser(t *testing.T) {
	if s := loginState(fbCookies("1000", "a"), []string{"https://www.facebook.com/"}); !s.LoggedIn || s.Blocked {
		t.Errorf("登入中：%+v", s)
	}
	if s := loginState(fbCookies("", ""), []string{"https://www.facebook.com/"}); s.LoggedIn {
		t.Errorf("沒有 c_user 不算登入：%+v", s)
	}
}

func TestLoginStateBlockedOnCheckpointOrLoginTab(t *testing.T) {
	for _, u := range []string{
		"https://www.facebook.com/checkpoint/828281030927956/?next=x",
		"https://www.facebook.com/login/?next=x",
	} {
		if s := loginState(fbCookies("1000", "a"), []string{"about:blank", u}); !s.Blocked {
			t.Errorf("%s 應該算還沒處理完", u)
		}
	}
}

// Mark 要在人動過之後才變：重登換了 xs、或分頁換了網址。
func TestLoginStateMarkChangesOnlyWhenSomethingChanged(t *testing.T) {
	home := []string{"https://www.facebook.com/"}
	a := loginState(fbCookies("1000", "a"), home)
	if b := loginState(fbCookies("1000", "a"), home); a.Mark != b.Mark {
		t.Error("什麼都沒變，Mark 卻變了")
	}
	if b := loginState(fbCookies("1000", "b"), home); a.Mark == b.Mark {
		t.Error("xs 換了（重新登入），Mark 應該要變")
	}
	if b := loginState(fbCookies("1000", "a"), []string{"https://www.facebook.com/groups/1/"}); a.Mark == b.Mark {
		t.Error("分頁網址換了，Mark 應該要變")
	}
	if b := loginState(fbCookies("1000", "a"), []string{"https://www.facebook.com/", "about:blank"}); a.Mark == b.Mark {
		t.Error("多開一個分頁，Mark 應該要變")
	}
}

// cookie 值是登入憑證，不能原樣出現在 Mark 裡。
func TestLoginStateMarkDoesNotLeakCookie(t *testing.T) {
	s := loginState(fbCookies("1000", "secret-session-value"), nil)
	if len(s.Mark) != 64 {
		t.Fatalf("Mark 應該是 sha256 hex：%q", s.Mark)
	}
}
