package main

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
)

// fakeFB 把所有請求導到本機的假 FB，並記下實際被打的主機，用來確認不會打到 FB 以外。
type fakeFB struct {
	srv   *httptest.Server
	hosts []string
	calls atomic.Int32
}

func (f *fakeFB) RoundTrip(r *http.Request) (*http.Response, error) {
	f.hosts = append(f.hosts, r.URL.Hostname())
	f.calls.Add(1)
	u, _ := url.Parse(f.srv.URL)
	r2 := r.Clone(r.Context())
	r2.URL.Scheme, r2.URL.Host = u.Scheme, u.Host
	return http.DefaultTransport.RoundTrip(r2)
}

func newFakeFB(t *testing.T, h http.HandlerFunc) (*linkResolver, *fakeFB) {
	t.Helper()
	f := &fakeFB{srv: httptest.NewServer(h)}
	t.Cleanup(f.srv.Close)
	r := newLinkResolver()
	r.client.Transport = f
	return r, f
}

func TestResolveShareLink(t *testing.T) {
	r, f := newFakeFB(t, func(w http.ResponseWriter, req *http.Request) {
		// 跟實測一樣：少了瀏覽器標頭就回 400
		if req.Header.Get("Sec-Fetch-Mode") != "navigate" {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		if req.Header.Get("Cookie") != "" {
			t.Error("展開分享連結不該帶 cookie")
		}
		switch req.URL.Path {
		case "/share/p/1AHm98CQGC/":
			http.Redirect(w, req, "https://www.facebook.com/story.php?story_fbid=1795439505916792&id=100063522803036", http.StatusFound)
		case "/share/r/abc/":
			http.Redirect(w, req, "https://www.facebook.com/share/p/1AHm98CQGC/", http.StatusFound)
		default:
			http.NotFound(w, req)
		}
	})
	cases := map[string]string{
		"https://www.facebook.com/share/p/1AHm98CQGC/?mibextid=wwXIfr": "1795439505916792",
		"facebook.com/share/p/1AHm98CQGC/":                             "1795439505916792",
		"https://m.facebook.com/share/r/abc/":                          "1795439505916792", // 兩跳
	}
	for in, want := range cases {
		id, link, err := r.resolve(context.Background(), in)
		if err != nil || id != want {
			t.Errorf("resolve(%q) = %q, %v; want %q", in, id, err, want)
		}
		if !strings.Contains(link, "story_fbid=") {
			t.Errorf("resolve(%q) link = %q，應是展開後的網址", in, link)
		}
	}
	for _, h := range f.hosts {
		if !isFBHost(h) {
			t.Errorf("打到了非 FB 主機 %q", h)
		}
	}
}

func TestResolveNeedsNoRequestForPlainLinks(t *testing.T) {
	r, f := newFakeFB(t, func(w http.ResponseWriter, req *http.Request) {
		t.Errorf("不該發請求：%s", req.URL)
	})
	cases := map[string]string{
		"https://www.facebook.com/groups/100000000000002/posts/800000000000001/":            "800000000000001",
		"https://m.facebook.com/story.php?story_fbid=800000000000001&id=1":                  "800000000000001",
		"https://www.facebook.com/groups/100000000000002/?multi_permalinks=800000000000001": "800000000000001",
		"https://www.facebook.com/photo/?fbid=800000000000003&set=a.1":                      "800000000000003",
		"https://www.facebook.com/reel/800000000000004":                                     "800000000000004",
		"https://www.facebook.com/somepage/videos/800000000000005/":                         "800000000000005",
		"800000000000001": "800000000000001",
	}
	for in, want := range cases {
		id, _, err := r.resolve(context.Background(), in)
		if err != nil || id != want {
			t.Errorf("resolve(%q) = %q, %v; want %q", in, id, err, want)
		}
	}
	if n := f.calls.Load(); n != 0 {
		t.Errorf("發了 %d 次請求", n)
	}
}

func TestResolveRefusesNonFB(t *testing.T) {
	r, f := newFakeFB(t, func(w http.ResponseWriter, req *http.Request) {
		t.Errorf("不該發請求：%s", req.URL)
	})
	for _, in := range []string{
		"https://evil.example/share/p/x/",
		"https://facebook.com.evil.example/share/p/x/",
		"ftp://www.facebook.com/share/p/x/",
		"隨便一段話",
	} {
		if _, _, err := r.resolve(context.Background(), in); !errors.Is(err, errNotFB) {
			t.Errorf("resolve(%q) err = %v, want errNotFB", in, err)
		}
	}
	if n := f.calls.Load(); n != 0 {
		t.Errorf("發了 %d 次請求", n)
	}
}

func TestResolveStopsWhenRedirectLeavesFB(t *testing.T) {
	r, f := newFakeFB(t, func(w http.ResponseWriter, req *http.Request) {
		http.Redirect(w, req, "https://evil.example/share/p/x/", http.StatusFound)
	})
	if _, _, err := r.resolve(context.Background(), "https://fb.me/abc"); !errors.Is(err, errNotFB) {
		t.Errorf("err = %v, want errNotFB", err)
	}
	if n := f.calls.Load(); n != 1 {
		t.Errorf("發了 %d 次請求，應只有展開 fb.me 那一次", n)
	}
}

func TestResolveOpaquePfbid(t *testing.T) {
	r, _ := newFakeFB(t, func(w http.ResponseWriter, req *http.Request) {
		http.Redirect(w, req, "https://www.facebook.com/somepage/posts/pfbid02AbCdEf123/", http.StatusFound)
	})
	for _, in := range []string{
		"https://www.facebook.com/somepage/posts/pfbid02AbCdEf123/",
		"https://www.facebook.com/share/p/xyz/",
	} {
		if _, _, err := r.resolve(context.Background(), in); !errors.Is(err, errOpaqueID) {
			t.Errorf("resolve(%q) err = %v, want errOpaqueID", in, err)
		}
	}
}

func TestResolveNonRedirectIsError(t *testing.T) {
	r, _ := newFakeFB(t, func(w http.ResponseWriter, req *http.Request) {
		w.WriteHeader(http.StatusBadRequest)
	})
	_, _, err := r.resolve(context.Background(), "https://www.facebook.com/share/p/xyz/")
	if err == nil || !strings.Contains(err.Error(), "400") {
		t.Errorf("err = %v，應說明 FB 回 400", err)
	}
}
