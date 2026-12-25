// Package parse 把社團動態的 DOM 轉成 listing。
//
// 定位方式分三層，每一層都是踩過坑才加上的：
//  1. 範圍限定在 role="feed" 之內 —— Messenger 的聊天列表在它外面
//  2. 單元錨點用 data-virtualized —— role="article" 是載入骨架不是貼文
//  3. 必須有 listing／post permalink —— 沒有的就不是社團貼文
package parse

import (
	"regexp"
	"strconv"
	"strings"
	"time"

	"golang.org/x/net/html"
)

type Listing struct {
	ID         string // commerce listing id 或 post id
	Kind       string // "listing" | "post"
	Permalink  string
	SellerID   string
	SellerName string
	Title      string // 商品卡片上的標題；一般貼文為空
	Text       string // story_message 子樹；feed 上是截斷版
	Truncated  bool   // 內文被 FB 截斷，完整版要另外請求 permalink
	Price      int    // 由內文判定，-1 表示沒抓到
	NTTag      int    // 結構化 NT$ 欄位，不可信，僅作輔助訊號
	Status     Status
	PostedAt   time.Time // FB 的相對時間換算而來；零值表示抓不到
	RawHTML    string    // 容器本身的 HTML，供解析器改版後重跑
}

var (
	reListing = regexp.MustCompile(`/commerce/listing/(\d+)`)
	rePost    = regexp.MustCompile(`/groups/\d+/(?:posts|permalink)/(\d+)`)
	reUser    = regexp.MustCompile(`/groups/\d+/user/(\d+)`)
	reProfile = regexp.MustCompile(`/marketplace/profile/(\d+)`)
	rePriceNT = regexp.MustCompile(`NT\$\s*([\d,]+)`)
	reSpace   = regexp.MustCompile(`\s+`)
)

func toInt(s string) int {
	v, err := strconv.Atoi(strings.ReplaceAll(s, ",", ""))
	if err != nil {
		return -1
	}
	return v
}

// Articles 取出動態牆上的貼文。
//
// 錨點是 data-virtualized —— FB 的虛擬列表用它標記每個貼文單元。
// 不要用 role="article"：那些是尚未載入的骨架佔位符，不是真實貼文。
func Articles(doc *html.Node) []Listing {
	return ArticlesAt(doc, time.Now())
}

// ArticlesAt 與 Articles 相同，但以指定的時間換算相對時間戳記。測試用。
func ArticlesAt(doc *html.Node, now time.Time) []Listing {
	return articlesAt(doc, now, "")
}

// ArticlesForGroup also resolves commerce attachments to posts in this group.
func ArticlesForGroup(doc *html.Node, groupID string) []Listing {
	return articlesAt(doc, time.Now(), groupID)
}

func articlesAt(doc *html.Node, now time.Time, groupID string) []Listing {
	idx := buildLabelIndex(doc) // 時間戳記的隱藏節點在 feed 之外，索引要用整份文件
	permalinks := embeddedPermalinks(doc)

	// 只在動態牆容器裡面找。data-virtualized 是 FB 給所有虛擬列表的通用標記，
	// 不是「這是貼文」的意思 —— Messenger 的聊天訊息列表也帶它，
	// 實測因此把一段私人對話當成貼文抓走。範圍限定是比事後過濾更根本的防線。
	root := doc
	if feed := findAttr(doc, "role", "feed"); feed != nil {
		root = feed
	}

	var out []Listing
	var walk func(*html.Node)
	walk = func(n *html.Node) {
		if n.Type == html.ElementNode && hasAttr(n, "data-virtualized") {
			if l, ok := fromArticle(n, groupID); ok {
				if link := choosePermalink(permalinks[l.ID], groupID); link != "" {
					l.Permalink = link
				}
				// 時間戳記的文字不在卡片裡 —— 卡片內的時間連結用 aria-labelledby
				// 指向 body 底下的隱藏節點，可見文字由無障礙名稱呈現。
				if t, ok := resolvePostedAt(collectLabelRefs(n), idx, now); ok {
					l.PostedAt = t
				}
				out = append(out, l)
			}
			return // 不進入巢狀單元，避免重複
		}
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			walk(c)
		}
	}
	walk(root)
	return out
}

// collectLabelRefs 蒐集子樹裡所有 aria-labelledby / aria-describedby 引用的 id。
func collectLabelRefs(n *html.Node) string {
	var ids []string
	var walk func(*html.Node)
	walk = func(n *html.Node) {
		if n.Type == html.ElementNode {
			for _, k := range [...]string{"aria-labelledby", "aria-describedby"} {
				if v := attr(n, k); v != "" {
					ids = append(ids, v)
				}
			}
		}
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			walk(c)
		}
	}
	walk(n)
	return strings.Join(ids, " ")
}

// buildLabelIndex 建立 id → 文字 的對照表。
func buildLabelIndex(doc *html.Node) labelIndex {
	idx := labelIndex{}
	var walk func(*html.Node)
	walk = func(n *html.Node) {
		if n.Type == html.ElementNode {
			if id := attr(n, "id"); id != "" {
				if t := normalize(text(n)); t != "" && len(t) < 40 {
					idx[id] = t
				}
			}
		}
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			walk(c)
		}
	}
	walk(doc)
	return idx
}

func findAttr(n *html.Node, key, val string) *html.Node {
	if n.Type == html.ElementNode && attr(n, key) == val {
		return n
	}
	for c := n.FirstChild; c != nil; c = c.NextSibling {
		if r := findAttr(c, key, val); r != nil {
			return r
		}
	}
	return nil
}

func hasAttr(n *html.Node, key string) bool {
	for _, a := range n.Attr {
		if a.Key == key {
			return true
		}
	}
	return false
}

func fromArticle(n *html.Node, groupID string) (Listing, bool) {
	l := Listing{Price: -1, Kind: "post"}

	// 內文只取 story_message 子樹。整張卡片含大量圖示與輔助標籤文字，會污染內容。
	if msg := findAttr(n, "data-ad-rendering-role", "story_message"); msg != nil {
		l.Text = normalize(text(msg))
	}
	full := normalize(text(n))
	// Empty descriptions are valid. The full card includes hidden Facebook
	// labels, timestamps and buttons, none of which belong in a notification.

	for _, a := range anchors(n) {
		if m := reListing.FindStringSubmatch(a.href); m != nil && l.ID == "" {
			l.ID, l.Kind, l.Permalink = m[1], "listing", "https://www.facebook.com/commerce/listing/"+m[1]+"/"
		}
		if m := rePost.FindStringSubmatch(a.href); m != nil && !strings.Contains(l.Permalink, "/groups/") &&
			GroupPostPermalink(absURL(a.href), groupID) != "" {
			if l.ID == "" {
				l.ID = m[1]
			}
			l.Permalink = absURL(a.href)
		}
	}
	l.SellerID, l.SellerName = author(n)

	// NT$ 欄位只作輔助訊號 —— 徵求貼文常填 9999 這類佔位值。
	if m := rePriceNT.FindStringSubmatch(full); m != nil {
		l.NTTag = toInt(m[1])
	} else {
		l.NTTag = -1
	}

	l.Truncated = strings.Contains(l.Text, "查看更多") || strings.Contains(l.Text, "……")
	l.Text = strings.TrimSpace(strings.TrimSuffix(strings.TrimSpace(l.Text), "查看更多"))
	l.Text = strings.TrimSpace(strings.TrimSuffix(l.Text, "……"))

	l.Price = ExtractPrice(l.Text)
	// 內文為主，但內文沒有數字時退回 NT$ 欄位 —— 徵求貼文常只在欄位填願付價。
	// 9999 是已知的佔位值，不能當價格用。
	if l.Price <= 0 && l.NTTag > 0 && l.NTTag != WantedSentinel {
		l.Price = l.NTTag
	}
	l.Status = DetectStatus(l.Text, l.NTTag)
	l.Title = ExtractTitle(n)
	if l.Text == "" {
		l.Status = DetectStatus(l.Title, l.NTTag)
	}

	// 只存容器本身的 HTML。整頁 4MB×每日近千次輪詢不可行，而重新解析只需要這塊。
	var buf strings.Builder
	if err := html.Render(&buf, n); err == nil {
		l.RawHTML = buf.String()
	}

	// 必須有 listing／post ID 才算數。
	//
	// 「有文字就算數」會外洩隱私：Messenger 的聊天視窗也是虛擬列表、
	// 同樣帶 data-virtualized，實測把一段私人對話當成貼文抓走並送進 Discord。
	// 沒有 permalink 的東西就不是社團貼文。
	//
	// 代價是 permalink 尚未渲染的貼文這一輪會被漏掉，下一輪再抓 ——
	// 漏一輪遠比洩漏私人內容便宜。
	return l, l.ID != ""
}

// author 找出貼文作者的 ID 與名稱，找不到就回空字串。
//
// 2026-12 起商品貼文的作者連結是 /marketplace/profile/ID/?product_id=…，
// 一般貼文仍是 /groups/G/user/ID/。留言者的連結也是後者，就放在卡片裡面，
// 所以留言與內文（可能 tag 別人）裡的連結都不算 —— 寧可沒有賣家，也不要記錯人：
// 記錯會讓靜音、盯人、去重全部套到留言者身上。
func author(card *html.Node) (id, name string) {
	links := authorAnchors(card)
	for _, re := range [...]*regexp.Regexp{reProfile, reUser} {
		for _, a := range links {
			if m := re.FindStringSubmatch(a.href); m != nil {
				return m[1], authorName(links, m[1])
			}
		}
	}
	return "", ""
}

// authorName 取這個人的連結上的名字。同一個人在卡片裡有兩個連結，
// 大頭貼那個文字是空的、姓名那個才有字，兩個的格式也不一定相同。
func authorName(links []anchor, id string) string {
	for _, a := range links {
		for _, re := range [...]*regexp.Regexp{reProfile, reUser} {
			m := re.FindStringSubmatch(a.href)
			if m == nil || m[1] != id {
				continue
			}
			if t := normalize(text(a.node)); t != "" && len([]rune(t)) <= 40 {
				return t
			}
		}
	}
	return ""
}

// authorAnchors 是卡片上可能屬於作者的連結：排除留言與內文。
func authorAnchors(card *html.Node) []anchor {
	return anchorsExcept(card, func(n *html.Node) bool {
		if attr(n, "data-ad-rendering-role") == "story_message" {
			return true
		}
		// 留言是卡片裡面的 role="article"。卡片自己、或包住整篇貼文的那層
		// 也可能帶同樣的 role，那種裡面會有內文。
		return n != card && attr(n, "role") == "article" &&
			findAttr(n, "data-ad-rendering-role", "story_message") == nil
	})
}

// absURL 去掉 query string 並補上主機名。
//
// href 可能是相對的（/groups/…）也可能已經是絕對的，無條件補前綴會產生
// https://www.facebook.comhttps://www.facebook.com/… 這種壞網址，
// 而且壞在抓取階段才會表現為逾時，離成因很遠。
func absURL(href string) string {
	u := strings.SplitN(href, "?", 2)[0]
	if strings.HasPrefix(u, "http://") || strings.HasPrefix(u, "https://") {
		return u
	}
	return "https://www.facebook.com" + u
}

func attr(n *html.Node, key string) string {
	for _, a := range n.Attr {
		if a.Key == key {
			return a.Val
		}
	}
	return ""
}

type anchor struct {
	href string
	node *html.Node
}

func anchors(n *html.Node) []anchor {
	return anchorsExcept(n, func(*html.Node) bool { return false })
}

// anchorsExcept 蒐集子樹裡的連結，skip 成立的節點整個不進去。
func anchorsExcept(n *html.Node, skip func(*html.Node) bool) []anchor {
	var out []anchor
	var walk func(*html.Node)
	walk = func(n *html.Node) {
		if n.Type == html.ElementNode && skip(n) {
			return
		}
		if n.Type == html.ElementNode && n.Data == "a" {
			if h := attr(n, "href"); h != "" {
				out = append(out, anchor{href: h, node: n})
			}
		}
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			walk(c)
		}
	}
	walk(n)
	return out
}

func text(n *html.Node) string {
	var b strings.Builder
	var walk func(*html.Node)
	walk = func(n *html.Node) {
		// svg 內含 <title>Facebook</title> 之類的圖示標題，會污染內文
		if n.Type == html.ElementNode && (n.Data == "script" || n.Data == "style" || n.Data == "svg") {
			return
		}
		if n.Type == html.TextNode {
			b.WriteString(n.Data)
			b.WriteString(" ")
		}
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			walk(c)
		}
	}
	walk(n)
	return b.String()
}

func normalize(s string) string {
	return strings.TrimSpace(reSpace.ReplaceAllString(s, " "))
}
