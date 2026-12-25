package parse

import (
	"encoding/json"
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

type jsonText struct {
	Text string `json:"text"`
}

type jsonPrice struct {
	Amount   string `json:"amount"`
	Currency string `json:"currency"`
}

// ListingPage 從詳情頁的 HTML 取出結構化資料，見 DetailPage。
func ListingPage(doc, postID string) (Detail, bool) {
	return DetailPage(doc, postID, "", "")
}

// DetailPage 從詳情頁取出「這一篇」的資料。
//
// 第二個回傳值表示目標的內容是否已經在頁面上，同時用來判斷載入好了沒。
// 只有照片、沒有文字描述的貼文仍算成功 —— 它的 creation_time 一樣有價值，
// 不該讓它反覆重試。目標沒出現則一律失敗：貼文頁會夾帶首頁動態裡別人的貼文，
// 2026-12-25 查到以前取全頁第一個欄位，把別人的內文、時間、地點存到這篇名下。
//
// id 是資料庫的主鍵，可能是商品 ID 也可能是貼文 ID；permalink 是實際開的網址。
// 網址是社團貼文時，以網址裡的貼文 ID 為準，只認那篇。groupID 用來濾掉跨社團轉貼的那幾份。
// id 空白（不知道要找誰），或頁面完全沒有身分資訊而網址又不是貼文時，才不篩選。
func DetailPage(doc, id, permalink, groupID string) (Detail, bool) {
	postID := postIDOf(permalink)
	if postID != "" && !strings.Contains(doc, `"post_id":"`+postID+`"`) {
		return Detail{Price: -1}, false // 等待載入時每秒會問一次，先擋掉不必解析的
	}

	own := scanOwnership(doc)
	if postID == "" && id != "" && own.hasPost(id) {
		postID = id
	}
	if postID != "" {
		mine := func(pos int) bool { return own.post(pos) == postID }
		d := extractDetail(doc, mine, mine)
		d.Permalink = GroupPostPermalink(permalink, groupID)
		if d.Permalink == "" {
			d.Permalink = resolvePermalink(doc, id, groupID)
		}
		return d, d.hasContent()
	}

	link := resolvePermalink(doc, id, groupID)
	if id == "" || len(own) == 0 {
		all := func(int) bool { return true }
		d := extractDetail(doc, all, all)
		d.Permalink = link
		return d, d.hasContent()
	}

	// 商品頁。欄位要嘛在這個商品（或它所屬的那篇貼文）底下，要嘛頁面沒標明屬於誰；
	// 標明是別的商品、別篇貼文的一律不收。
	storyID := postIDOf(link)
	ours := func(pos int) bool {
		return own.item(pos) == id || (storyID != "" && own.post(pos) == storyID)
	}
	d := extractDetail(doc, ours, ours)
	d.Permalink = link
	confirmed := d.hasContent()
	if confirmed && len(decodeAll[jsonText](doc, `"redacted_description":`, ours)) > 0 {
		return d, true
	}

	// 歸屬不明的只拿來補空缺，而且要有商品專用的描述欄位才算數：
	// 光有一個時間、一段 message，可能是任何東西的。
	d.fillFrom(extractDetail(doc, func(pos int) bool {
		return ours(pos) || (own.item(pos) == "" && own.post(pos) == "")
	}, ours))
	return d, confirmed || d.Description != ""
}

func (d *Detail) fillFrom(o Detail) {
	if d.Description == "" {
		d.Description = o.Description
	}
	if d.CreatedAt.IsZero() {
		d.CreatedAt = o.CreatedAt
	}
	if d.Location == "" {
		d.Location = o.Location
	}
	if d.Price < 0 {
		d.Price, d.Currency = o.Price, o.Currency
	}
	if len(d.Photos) == 0 {
		d.Photos = o.Photos
	}
}

func (d Detail) hasContent() bool { return d.Description != "" || !d.CreatedAt.IsZero() }

// postIDOf 取出社團貼文網址裡的貼文 ID，不是社團貼文就回空字串。
func postIDOf(link string) string {
	m := reGroupPostPath.FindStringSubmatch(strings.TrimPrefix(GroupPostPermalink(link, ""), "https://www.facebook.com"))
	if m == nil {
		return ""
	}
	return m[2]
}

func resolvePermalink(doc, id, groupID string) string {
	root, err := html.Parse(strings.NewReader(doc))
	if err != nil {
		return ""
	}
	return choosePermalink(embeddedPermalinks(root)[id], groupID)
}

// extractDetail 只看 mine 認可的位置，取出內文、時間、地點、價格與照片。
// message 這個欄位名太普通，另外用 mineMessage 決定要不要收。
func extractDetail(doc string, mine, mineMessage func(pos int) bool) Detail {
	d := Detail{Price: -1}

	// 商品頁用 redacted_description；一般貼文頁沒有這個欄位，內文在 message.text。
	// 貼文頁裡 message 會出現很多次，有的是 null、有的是別種物件，要取第一個有字的。
	texts := append(decodeAll[jsonText](doc, `"redacted_description":`, mine),
		decodeAll[jsonText](doc, `"message":`, mineMessage)...)
	for _, v := range texts {
		if d.Description = strings.TrimSpace(v.Text); d.Description != "" {
			break
		}
	}
	for _, v := range decodeAll[int64](doc, `"creation_time":`, mine) {
		if v > 0 {
			d.CreatedAt = time.Unix(v, 0)
			break
		}
	}
	for _, v := range decodeAll[jsonText](doc, `"location_text":`, mine) {
		if d.Location = strings.TrimSpace(v.Text); d.Location != "" {
			break
		}
	}
	for _, v := range decodeAll[jsonPrice](doc, `"listing_price":`, mine) {
		if v == (jsonPrice{}) {
			continue
		}
		if n, err := strconv.Atoi(v.Amount); err == nil {
			d.Price = n
		}
		d.Currency = v.Currency
		break
	}

	d.Photos = extractPhotos(doc, mine)
	return d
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
// 只收 mine 認可的位置。以前掃整頁，2026-11-24 到 12-01 約八成五的貼文
// 混進了別篇的照片，有幾張被塞進二十則貼文。
func extractPhotos(doc string, mine func(pos int) bool) []Photo {
	var out []Photo
	seen := map[string]bool{}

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

	// 只取第一份，後面的是同一批的重複渲染
	if lists := decodeAll[[]jsonPhoto](doc, `"listing_photos":`, mine); len(lists) > 0 {
		for _, p := range lists[0] {
			add(Photo{ID: p.ID, URL: p.Image.URI,
				Width: p.Image.Width, Height: p.Image.Height,
				Caption: strings.TrimSpace(p.Caption)})
		}
	}

	// 多圖貼文的其餘照片在 all_subattachments.nodes[].media.image。
	// 貼文頁的初始 HTML 只渲染封面，但這個欄位帶了一整批 ——
	// 實測一則 42 張圖的貼文，photo_image 只有 1 張，這裡有其餘的。
	// 先取這裡，讓順序以附件順序為準。
	for _, v := range decodeAll[jsonSubattachments](doc, `"all_subattachments":`, mine) {
		for _, n := range v.Nodes {
			add(Photo{URL: n.Media.Image.URI,
				Width: n.Media.Image.Width, Height: n.Media.Image.Height})
		}
	}

	for _, v := range decodeAll[jsonImage](doc, `"photo_image":`, mine) {
		add(Photo{URL: v.URI, Width: v.Width, Height: v.Height})
	}

	return out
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

// decodeAll 找出所有 needle 之後的 JSON 值並解碼，
// 只看 mine 認可的位置。同一份文件裡這些欄位會出現多次（不同渲染脈絡、不同貼文）。
//
// 不用正則抓字串內容：JSON 裡的中文是 \uXXXX 跳脫、引號是 \"，
// 正則要正確處理這些跳脫很容易出錯，交給 decoder 才可靠。
func decodeAll[T any](doc, needle string, mine func(pos int) bool) []T {
	var out []T
	for i := 0; ; {
		j := strings.Index(doc[i:], needle)
		if j < 0 {
			return out
		}
		pos := i + j
		i = pos + len(needle)
		if !mine(pos) {
			continue
		}
		var v T
		if err := json.NewDecoder(strings.NewReader(doc[i:])).Decode(&v); err == nil {
			out = append(out, v)
		}
	}
}
