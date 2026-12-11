package main

import (
	"context"
	"errors"
	"log"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"

	"golang.org/x/net/html"

	"fbwatch/internal/parse"
)

// /post 讓比價 bot 讀 fbwatch 沒收錄的 FB 貼文（別的社團、粉絲專頁、朋友分享的連結）。
//
// 用的是輪詢那個已登入的 Chrome：FB 看到的始終是同一台裝置、同一個人。
// 不另外開一個瀏覽器，因為同一個帳號出現兩種裝置指紋正是上一個帳號被封的主因。
//
// 網址來自 bot，而 bot 讀的是陌生人寫的貼文，所以只接受幾種貼文網址的形狀，
// 而且自己重組網址再開：不會原樣打開對方給的字串，也就開不到設定頁、登出這類頁面。

// errNoPost 是頁面開了但沒有貼文內容（刪文、不公開、沒權限）。
var errNoPost = errors.New("頁面沒有貼文內容")

var (
	// 社團 ID 或代稱；貼文 ID 可能是數字，也可能是 pfbid0 開頭的混淆字串
	reGroupPost = regexp.MustCompile(`^/groups/([A-Za-z0-9.]{1,80})/(?:posts|permalink)/(\d{8,25}|pfbid0[0-9A-Za-z]{10,80})/?$`)
	reNamedPost = regexp.MustCompile(`^/([A-Za-z0-9.]{1,80})/posts/(\d{8,25}|pfbid0[0-9A-Za-z]{10,80})/?$`)
	reStoryID   = regexp.MustCompile(`^(\d{8,25}|pfbid0[0-9A-Za-z]{10,80})$`)
	reOwnerID   = regexp.MustCompile(`^\d{1,25}$`)
	reNumericID = regexp.MustCompile(`^\d{8,25}$`)
)

// 個人頁、粉專頁跟這些系統路徑撞名時，reNamedPost 會誤以為是貼文。
var reservedFirstSegment = map[string]bool{
	"groups": true, "settings": true, "login": true, "logout": true, "help": true,
	"privacy": true, "policies": true, "messages": true, "marketplace": true,
	"watch": true, "reel": true, "photo": true, "photo.php": true, "share": true,
}

// canonicalPostURL 檢查並重組貼文網址。postID 是數字 ID（混淆 ID 時為空字串），
// 用來只取這篇的照片。
func canonicalPostURL(raw string) (link, postID string, ok bool) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Scheme != "https" {
		return "", "", false
	}
	switch strings.ToLower(u.Hostname()) {
	case "www.facebook.com", "facebook.com", "m.facebook.com", "web.facebook.com", "mbasic.facebook.com":
	default:
		return "", "", false
	}
	if m := reGroupPost.FindStringSubmatch(u.Path); m != nil {
		return "https://www.facebook.com/groups/" + m[1] + "/posts/" + m[2] + "/", numericOnly(m[2]), true
	}
	if m := reNamedPost.FindStringSubmatch(u.Path); m != nil && !reservedFirstSegment[strings.ToLower(m[1])] {
		return "https://www.facebook.com/" + m[1] + "/posts/" + m[2] + "/", numericOnly(m[2]), true
	}
	if u.Path == "/permalink.php" || u.Path == "/story.php" {
		q := u.Query()
		story, owner := q.Get("story_fbid"), q.Get("id")
		if reStoryID.MatchString(story) && reOwnerID.MatchString(owner) {
			v := url.Values{"story_fbid": {story}, "id": {owner}}
			return "https://www.facebook.com/permalink.php?" + v.Encode(), numericOnly(story), true
		}
	}
	return "", "", false
}

func numericOnly(id string) string {
	if reNumericID.MatchString(id) {
		return id
	}
	return ""
}

type postResponse struct {
	URL       string          `json:"url"`
	FetchedAt time.Time       `json:"fetched_at"`
	Text      string          `json:"text"`
	CreatedAt *time.Time      `json:"created_at,omitempty"`
	Photos    []string        `json:"photos"`
	Total     int             `json:"total"`
	Comments  []parse.Comment `json:"comments"`
}

// 照片最多回幾張的網址。MCP 那邊預設只附 4 張，這裡給到上限 8 張。
const postMaxPhotos = 8

func (s *commentServer) servePost(w http.ResponseWriter, r *http.Request) {
	if !s.authorized(r) {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}
	link, postID, ok := canonicalPostURL(r.URL.Query().Get("url"))
	if !ok {
		http.Error(w, "只接受 FB 貼文網址（社團貼文、粉專或個人貼文、permalink.php）", http.StatusBadRequest)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), commentsDeadline)
	defer cancel()
	resp, err := s.post(ctx, link, postID)
	writeResult(w, "貼文現抓 "+link, resp, err)
}

func (s *commentServer) post(ctx context.Context, link, postID string) (postResponse, error) {
	doc, err := s.open(ctx, link)
	if err != nil {
		return postResponse{}, err
	}
	resp, err := extractPost(doc, link, postID)
	if err == nil {
		log.Printf("貼文現抓 %s：內文 %d 字、%d 張照片、%d 則留言", link, len([]rune(resp.Text)), len(resp.Photos), len(resp.Comments))
	}
	return resp, err
}

// extractPost 從貼文頁取出內文、時間、照片與留言。拆出來是為了不開瀏覽器也能測。
func extractPost(doc, link, postID string) (postResponse, error) {
	resp := postResponse{URL: link, FetchedAt: time.Now(), Photos: []string{}, Comments: []parse.Comment{}}
	d, hasPost := parse.ListingPage(doc, postID)
	resp.Text = d.Description
	if !d.CreatedAt.IsZero() {
		t := d.CreatedAt
		resp.CreatedAt = &t
	}
	for _, p := range d.Photos {
		if len(resp.Photos) == postMaxPhotos {
			break
		}
		if p.URL != "" {
			resp.Photos = append(resp.Photos, p.URL)
		}
	}
	if root, err := html.Parse(strings.NewReader(doc)); err == nil {
		c := parse.ParseComments(root)
		resp.Total = c.Total
		if c.List != nil {
			resp.Comments = c.List
		}
	}
	// 只有照片的貼文沒有內文也沒關係；什麼都沒有才是沒權限或被刪
	if !hasPost && len(resp.Photos) == 0 && len(resp.Comments) == 0 {
		return postResponse{}, errNoPost
	}
	return resp, nil
}
