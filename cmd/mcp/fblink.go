package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"
)

// FB 的分享連結（/share/p/…、fb.me/…）裡沒有貼文 ID，要問 FB 一次才知道指向哪篇。
// 這一步不帶任何 cookie、不經過 collector 的瀏覽器：未登入的請求就會拿到 302，
// Location 是帶 story_fbid 的原始網址。帳號完全不參與，所以不會增加帳號風險。
//
// 只對 FB 自己的網域發請求。參照字串來自 bot，而 bot 讀的是陌生人寫的貼文，
// 不能讓它借這個工具去打任意網址。

var errNotFB = errors.New("不是 FB 的連結")

// errOpaqueID 是 /posts/pfbid0… 這種混淆過的 ID。本地資料存的是數字 ID，
// 對不起來；要開頁面才知道真正的 ID。
var errOpaqueID = errors.New("混淆過的貼文 ID")

var rePfbid = regexp.MustCompile(`/(?:posts|permalink)/(pfbid0[0-9A-Za-z]+)`)

type linkResolver struct {
	client *http.Client
}

func newLinkResolver() *linkResolver {
	return &linkResolver{client: &http.Client{
		Timeout: 15 * time.Second,
		// 自己一跳一跳看 Location：每一跳都要先確認還在 FB 網域，
		// 而且拿到帶 ID 的網址就停，不必真的把貼文頁載下來。
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}}
}

// 少了這些標頭，FB 對分享連結回 400 而不是 302（2026-12-11 實測）。
var browserHeaders = map[string]string{
	"User-Agent":      "Mozilla/5.0 (X11; Linux x86_64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/158.0.0.0 Safari/537.36",
	"Accept":          "text/html,application/xhtml+xml",
	"Accept-Language": "zh-TW,zh;q=0.9",
	"Sec-Fetch-Mode":  "navigate",
	"Sec-Fetch-Dest":  "document",
	"Sec-Fetch-Site":  "none",
}

// resolve 把任何形式的 FB 貼文參照變成數字 ID。
// 回傳的 link 是最後看到的網址，查不到本地資料時可以讓使用者知道指向哪裡。
func (r *linkResolver) resolve(ctx context.Context, ref string) (id, link string, err error) {
	ref = strings.TrimSpace(strings.Trim(strings.TrimSpace(ref), "<>"))
	if id, ok := parseFBRef(ref); ok {
		return id, ref, nil
	}
	u, err := fbURL(ref)
	if err != nil {
		return "", ref, err
	}
	for hop := 0; hop < 3; hop++ {
		if m := rePfbid.FindStringSubmatch(u.Path); m != nil {
			return "", u.String(), errOpaqueID
		}
		if !isShareLink(u) {
			return "", u.String(), fmt.Errorf("連結裡找不到貼文 ID")
		}
		next, err := r.follow(ctx, u)
		if err != nil {
			return "", u.String(), err
		}
		if id, ok := parseFBRef(next.String()); ok {
			return id, next.String(), nil
		}
		if !isFBHost(next.Hostname()) {
			return "", next.String(), errNotFB
		}
		u = next
	}
	return "", u.String(), fmt.Errorf("轉址太多層")
}

func (r *linkResolver) follow(ctx context.Context, u *url.URL) (*url.URL, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return nil, err
	}
	for k, v := range browserHeaders {
		req.Header.Set(k, v)
	}
	resp, err := r.client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("展開分享連結失敗：%w", err)
	}
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 64<<10))
	resp.Body.Close()
	loc := resp.Header.Get("Location")
	if resp.StatusCode < 300 || resp.StatusCode >= 400 || loc == "" {
		return nil, fmt.Errorf("展開分享連結失敗：FB 回 HTTP %d，沒有轉址", resp.StatusCode)
	}
	next, err := u.Parse(loc)
	if err != nil {
		return nil, fmt.Errorf("展開分享連結失敗：轉址網址看不懂")
	}
	return next, nil
}

// fbURL 解析網址並確認是 FB 網域。沒寫 scheme 的（facebook.com/share/…）補上 https。
func fbURL(ref string) (*url.URL, error) {
	if !strings.Contains(ref, "://") {
		ref = "https://" + ref
	}
	u, err := url.Parse(ref)
	if err != nil || u.Hostname() == "" {
		return nil, errNotFB
	}
	if u.Scheme != "https" && u.Scheme != "http" || !isFBHost(u.Hostname()) {
		return nil, errNotFB
	}
	u.Scheme = "https"
	return u, nil
}

func isFBHost(h string) bool {
	h = strings.ToLower(h)
	switch h {
	case "facebook.com", "fb.me", "fb.watch", "fb.com":
		return true
	}
	return strings.HasSuffix(h, ".facebook.com") || strings.HasSuffix(h, ".fb.com")
}

// isShareLink 判斷這個網址是否只是指向別處的短連結。
func isShareLink(u *url.URL) bool {
	switch strings.ToLower(u.Hostname()) {
	case "fb.me", "fb.watch":
		return true
	}
	return strings.HasPrefix(u.Path, "/share/")
}

// refProblem 把 resolve 的錯誤換成給模型看的說明。
func refProblem(link string, err error) string {
	switch {
	case errors.Is(err, errNotFB):
		return "這不是 FB 的連結。這個工具只處理 FB 貼文；其他網站用 web_fetch。"
	case errors.Is(err, errOpaqueID):
		return fmt.Sprintf("這個連結用的是 FB 混淆過的貼文 ID（%s），本地資料對不起來。"+
			"請使用者改貼社團裡「分享 → 複製連結」的網址，或貼文時間點開後的網址。", link)
	}
	return fmt.Sprintf("看不懂這個參照（%v）。請給 FB 貼文連結或貼文 ID。", err)
}
