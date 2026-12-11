package main

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"
)

func TestCanonicalPostURL(t *testing.T) {
	ok := map[string][2]string{
		"https://www.facebook.com/groups/227104705681276/posts/1765135401878191/?ref=share": {"https://www.facebook.com/groups/227104705681276/posts/1765135401878191/", "1765135401878191"},
		"https://m.facebook.com/groups/somegroup/permalink/1765135401878191":                {"https://www.facebook.com/groups/somegroup/posts/1765135401878191/", "1765135401878191"},
		"https://www.facebook.com/story.php?story_fbid=1795439505916792&id=100063522803036&rdid=x&share_url=y": {
			"https://www.facebook.com/permalink.php?id=100063522803036&story_fbid=1795439505916792", "1795439505916792"},
		"https://www.facebook.com/somepage/posts/pfbid02AbCdEfGh123456789/": {"https://www.facebook.com/somepage/posts/pfbid02AbCdEfGh123456789/", ""},
	}
	for in, want := range ok {
		link, id, good := canonicalPostURL(in)
		if !good || link != want[0] || id != want[1] {
			t.Errorf("canonicalPostURL(%q) = %q, %q, %v; want %q, %q", in, link, id, good, want[0], want[1])
		}
	}
	for _, in := range []string{
		"https://evil.example/groups/1/posts/12345678901/",
		"https://www.facebook.com.evil.example/groups/1/posts/12345678901/",
		"http://www.facebook.com/groups/1/posts/12345678901/", // 只收 https
		"https://www.facebook.com/settings/posts/12345678901/",
		"https://www.facebook.com/logout.php",
		"https://www.facebook.com/groups/1/",
		"https://www.facebook.com/permalink.php?story_fbid=12345678901&id=1&next=https://evil.example",
		"https://www.facebook.com/a/b/posts/12345678901/",
		"javascript:alert(1)",
	} {
		if link, _, good := canonicalPostURL(in); good {
			// next= 那個例子要看的是重組後有沒有把參數丟掉，接受但不能帶出去
			if strings.Contains(in, "next=") && !strings.Contains(link, "evil") {
				continue
			}
			t.Errorf("canonicalPostURL(%q) 應拒絕，得到 %q", in, link)
		}
	}
}

const postPage = `<script type="application/json">{"message":{"text":"出售 星際戰士 一盒 800"},"creation_time":1797000000}</script>` + pageWithComment

func callPost(s *commentServer, auth, raw string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(http.MethodGet, "/post?url="+url.QueryEscape(raw), nil)
	if auth != "" {
		r.Header.Set("Authorization", auth)
	}
	w := httptest.NewRecorder()
	s.servePost(w, r)
	return w
}

func newPostServer(loads *[]string, page string) *commentServer {
	s := newCommentServer(fakePermalinks{}, nil, "tok")
	s.load = func(_ context.Context, u string) (string, error) {
		*loads = append(*loads, u)
		return page, nil
	}
	return s
}

func TestPostAuthAndValidation(t *testing.T) {
	var loads []string
	s := newPostServer(&loads, postPage)
	if w := callPost(s, "", "https://www.facebook.com/groups/1/posts/12345678901/"); w.Code != http.StatusUnauthorized {
		t.Errorf("no token: %d", w.Code)
	}
	if w := callPost(s, "Bearer tok", "https://evil.example/"); w.Code != http.StatusBadRequest {
		t.Errorf("non-FB: %d", w.Code)
	}
	if len(loads) != 0 {
		t.Errorf("no page should be opened, got %v", loads)
	}
}

func TestPostOpensCanonicalURLAndExtracts(t *testing.T) {
	var loads []string
	s := newPostServer(&loads, postPage)
	w := callPost(s, "Bearer tok", "https://m.facebook.com/story.php?story_fbid=1795439505916792&id=100063522803036&share_url=x")
	if w.Code != http.StatusOK {
		t.Fatalf("got %d %s", w.Code, w.Body.String())
	}
	if len(loads) != 1 || loads[0] != "https://www.facebook.com/permalink.php?id=100063522803036&story_fbid=1795439505916792" {
		t.Errorf("loads = %v", loads)
	}
	body := w.Body.String()
	for _, want := range []string{"星際戰士 一盒 800", "還在嗎", `"created_at"`} {
		if !strings.Contains(body, want) {
			t.Errorf("回應缺少 %q：%s", want, body)
		}
	}
}

func TestPostEmptyPageIsNotFound(t *testing.T) {
	var loads []string
	s := newPostServer(&loads, `<html><body>這個內容目前無法顯示</body></html>`)
	if w := callPost(s, "Bearer tok", "https://www.facebook.com/groups/1/posts/12345678901/"); w.Code != http.StatusNotFound {
		t.Errorf("got %d %s", w.Code, w.Body.String())
	}
}

func TestPostRefusedWhenHalted(t *testing.T) {
	var loads []string
	s := newPostServer(&loads, postPage)
	halted.Store(true)
	defer halted.Store(false)
	if w := callPost(s, "Bearer tok", "https://www.facebook.com/groups/1/posts/12345678901/"); w.Code != http.StatusServiceUnavailable {
		t.Errorf("got %d", w.Code)
	}
	if len(loads) != 0 {
		t.Errorf("halted 時不該開頁：%v", loads)
	}
}

func TestBotHourlyQuotaSharedAcrossEndpoints(t *testing.T) {
	var loads []string
	s := newPostServer(&loads, postPage)
	now := time.Now()
	for i := 0; i < botHourlyMax; i++ {
		s.recent = append(s.recent, now.Add(-time.Duration(i)*time.Minute))
	}
	if w := callPost(s, "Bearer tok", "https://www.facebook.com/groups/1/posts/12345678901/"); w.Code != http.StatusTooManyRequests {
		t.Errorf("post over quota: %d", w.Code)
	}
	s2 := newTestServer(&loads)
	s2.recent = s.recent
	if w := call(s2, "Bearer tok", "1234567890"); w.Code != http.StatusTooManyRequests {
		t.Errorf("comments over quota: %d", w.Code)
	}
	if len(loads) != 0 {
		t.Errorf("超過額度不該開頁：%v", loads)
	}
	// 一小時前的紀錄要過期
	s.recent = []time.Time{now.Add(-61 * time.Minute)}
	if !s.takeQuota(now) || len(s.recent) != 1 {
		t.Errorf("過期紀錄沒被清掉：%v", s.recent)
	}
}
