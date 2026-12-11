package parse

import (
	"encoding/json"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"golang.org/x/net/html"
)

// Detail 是從 listing 詳情頁的內嵌 JSON 取得的資料。
//
// 詳情頁的 DOM 描述同樣被伺服器端截斷（也有「查看更多」），
// 但內嵌 JSON 裡是完整的，所以不需要任何點擊或互動。
type Detail struct {
	Permalink   string // verified group post URL, distinct from the listing ID
	Description string
	CreatedAt   time.Time // 精確的 unix 時間，優於 feed 上的相對時間推算
	Location    string
	Price       int
	Currency    string
	Photos      []Photo
}

// Photo 是商品照片。
//
// Caption 是 FB 自動生成的圖片描述，含影像辨識出的文字（常包含產品名稱），
// 對之後的關鍵字搜尋是免費的索引來源。
type Photo struct {
	ID      string
	URL     string
	Width   int
	Height  int
	Caption string
}

type jsonPhoto struct {
	ID      string `json:"id"`
	Caption string `json:"accessibility_caption"`
	Image   struct {
		URI    string `json:"uri"`
		Width  int    `json:"width"`
		Height int    `json:"height"`
	} `json:"image"`
}

// 貼文頁的內文所在。整串比對，見 ListingPage 裡的說明。
const msgNeedle = `"message":{"text":`

type jsonText struct {
	Text string `json:"text"`
}

type jsonPrice struct {
	Amount   string `json:"amount"`
	Currency string `json:"currency"`
}

// ListingPage 從詳情頁的 HTML 取出結構化資料。
//
// 第二個回傳值表示是否認得這是一個商品頁。只有照片、沒有文字描述的貼文
// 仍算成功 —— 它的 creation_time 一樣有價值，不該讓它反覆重試。
//
// postID 是這頁要看的貼文；照片只取屬於它的，見 extractPhotos。空字串就不篩。
func ListingPage(doc, postID string) (Detail, bool) {
	return ListingPageInGroup(doc, postID, "")
}

// ListingPageInGroup restricts cross-posted listings to the monitored group.
func ListingPageInGroup(doc, postID, groupID string) (Detail, bool) {
	var d Detail
	if root, err := html.Parse(strings.NewReader(doc)); err == nil {
		d.Permalink = choosePermalink(embeddedPermalinks(root)[postID], groupID)
	}

	// 商品頁用 redacted_description；一般貼文頁沒有這個欄位，內文在 message.text。
	var desc jsonText
	if decodeFieldAfter(doc, "redacted_description", &desc) {
		d.Description = strings.TrimSpace(desc.Text)
	}
	if d.Description == "" {
		// 必須比對 `"message":{"text":` 整串。單看 `"message":` 在貼文頁
		// 會命中一堆別的東西（多半是 null），結果解出空字串。
		if i := strings.Index(doc, msgNeedle); i >= 0 {
			var msg jsonText
			if err := json.NewDecoder(
				strings.NewReader(doc[i+len(`"message":`):]),
			).Decode(&msg); err == nil {
				d.Description = strings.TrimSpace(msg.Text)
			}
		}
	}

	var ct int64
	if decodeFieldAfter(doc, "creation_time", &ct) && ct > 0 {
		d.CreatedAt = time.Unix(ct, 0)
	}

	var loc jsonText
	if decodeFieldAfter(doc, "location_text", &loc) {
		d.Location = strings.TrimSpace(loc.Text)
	}

	var price jsonPrice
	d.Price = -1
	if decodeFieldAfter(doc, "listing_price", &price) {
		if v, err := strconv.Atoi(price.Amount); err == nil {
			d.Price = v
		}
		d.Currency = price.Currency
	}

	photoPostID := postID
	if link := d.Permalink; link != "" {
		// The database identity remains the commerce ID. Photo ownership in
		// embedded Stories uses the different post ID.
		m := reGroupPostPath.FindStringSubmatch(strings.TrimPrefix(link, "https://www.facebook.com"))
		photoPostID = m[2]
	}
	d.Photos = extractPhotos(doc, photoPostID)
	return d, d.Description != "" || !d.CreatedAt.IsZero()
}

// minPhotoEdge 濾掉大頭貼、圖示這類小圖。
// 商品照片遠大於此；實測誤抓過 80x80 的大頭貼。
const minPhotoEdge = 200

// extractPhotos 同時支援兩種頁型：
//   - 商品頁：listing_photos[].image
//   - 貼文頁：all_subattachments.nodes[].media.image 與 media.photo_image
//
// 只從這幾個已知欄位取，不是掃整份文件找 scontent 網址 ——
// 那會連大頭貼、表情符號、介面圖示一起抓進來。
//
// 貼文頁除了目標貼文，後面還會附上另一篇完整的貼文：同一個賣家跨社團轉貼的那篇，
// 或同社團裡別人的貼文。每篇在 JSON 裡都以 "post_id":"…" 開頭、照片欄位跟在後面，
// 所以一個照片欄位屬於它前面最近的那個 post_id。以前掃整頁，2026-11-24 到 12-01
// 約八成五的貼文混進了別篇的照片，有幾張被塞進二十則貼文。
// 頁面裡找不到目標的 post_id（例如商品頁）時沒辦法歸屬，就照舊全收。
func extractPhotos(doc, postID string) []Photo {
	var out []Photo
	seen := map[string]bool{}

	owner := postOwners(doc)
	scoped := postID != "" && strings.Contains(doc, `"post_id":"`+postID+`"`)
	mine := func(pos int) bool { return !scoped || owner(pos) == postID }

	add := func(p Photo) {
		if p.URL == "" || p.Width < minPhotoEdge || p.Height < minPhotoEdge {
			return
		}
		// 同一張圖會在不同渲染脈絡重複出現，網址的 query 帶不同簽章，
		// 用路徑部分去重才有效
		key := p.URL
		if i := strings.IndexByte(key, '?'); i >= 0 {
			key = key[:i]
		}
		if seen[key] {
			return
		}
		seen[key] = true
		out = append(out, p)
	}

	for _, at := range decodeAllAt[[]jsonPhoto](doc, `"listing_photos":`) {
		if !mine(at.pos) {
			continue
		}
		for _, p := range at.v {
			add(Photo{ID: p.ID, URL: p.Image.URI,
				Width: p.Image.Width, Height: p.Image.Height,
				Caption: strings.TrimSpace(p.Caption)})
		}
		break // 商品頁的 listing_photos 只取第一份，後面的是同一批的重複渲染
	}

	// 多圖貼文的其餘照片在 all_subattachments.nodes[].media.image。
	// 貼文頁的初始 HTML 只渲染封面，但這個欄位帶了一整批 ——
	// 實測一則 42 張圖的貼文，photo_image 只有 1 張，這裡有其餘的。
	// 先取這裡，讓順序以附件順序為準。
	for _, at := range decodeAllAt[jsonSubattachments](doc, `"all_subattachments":`) {
		if !mine(at.pos) {
			continue
		}
		for _, n := range at.v.Nodes {
			add(Photo{URL: n.Media.Image.URI,
				Width: n.Media.Image.Width, Height: n.Media.Image.Height})
		}
	}

	for _, at := range decodeAllAt[jsonImage](doc, `"photo_image":`) {
		if mine(at.pos) {
			add(Photo{URL: at.v.URI, Width: at.v.Width, Height: at.v.Height})
		}
	}

	return out
}

var rePostID = regexp.MustCompile(`"post_id":"(\d+)"`)

// postOwners 回傳一個函式：給文件裡的位置，回答它前面最近的 post_id 是哪篇。
func postOwners(doc string) func(pos int) string {
	locs := rePostID.FindAllStringSubmatchIndex(doc, -1)
	return func(pos int) string {
		i := sort.Search(len(locs), func(i int) bool { return locs[i][0] >= pos })
		if i == 0 {
			return ""
		}
		l := locs[i-1]
		return doc[l[2]:l[3]]
	}
}

type jsonImage struct {
	URI    string `json:"uri"`
	Width  int    `json:"width"`
	Height int    `json:"height"`
}

type jsonSubattachments struct {
	Count int `json:"count"`
	Nodes []struct {
		Media struct {
			Image jsonImage `json:"image"`
		} `json:"media"`
	} `json:"nodes"`
}

type decodedAt[T any] struct {
	pos int // needle 在文件裡的位置
	v   T
}

// decodeAllAt 找出所有 needle 之後的 JSON 值並解碼，連同位置一起回傳。
// 同一份文件裡這些欄位會出現多次（不同渲染脈絡、不同貼文），全部都要看。
func decodeAllAt[T any](doc, needle string) []decodedAt[T] {
	var out []decodedAt[T]
	for i := 0; ; {
		j := strings.Index(doc[i:], needle)
		if j < 0 {
			return out
		}
		pos := i + j
		i = pos + len(needle)
		var v T
		if err := json.NewDecoder(strings.NewReader(doc[i:])).Decode(&v); err == nil {
			out = append(out, decodedAt[T]{pos, v})
		}
	}
}

// decodeFieldAfter 找到 `"key":` 之後用 json.Decoder 解析接下來那個值。
//
// 不用正則抓字串內容：JSON 裡的中文是 \uXXXX 跳脫、引號是 \"，
// 正則要正確處理這些跳脫很容易出錯，交給 decoder 才可靠。
func decodeFieldAfter(s, key string, v any) bool {
	needle := `"` + key + `":`
	i := strings.Index(s, needle)
	if i < 0 {
		return false
	}
	dec := json.NewDecoder(strings.NewReader(s[i+len(needle):]))
	return dec.Decode(v) == nil
}
