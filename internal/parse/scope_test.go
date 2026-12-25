package parse

import (
	"fmt"
	"strings"
	"testing"
)

// 貼文頁的最小結構，內容全是編的。巢狀方式取自 2026-12-25 的實際頁面：
// 貼文是一個帶 post_id 的 Story，內文、照片、附掛的商品都在它底下。
func story(postID, itemID, body, place string, created int) string {
	return fmt.Sprintf(`{"__typename":"Story","post_id":"%[1]s","creation_time":%[5]d,
	 "permalink_url":"https:\/\/www.facebook.com\/groups\/123\/posts\/%[1]s",
	 "attachments":[{"styles":{"attachment":{
	   "photo_image":{"uri":"https://scontent.test/%[1]s.jpg","width":800,"height":800},
	   "target":{"__typename":"GroupCommerceProductItem","id":"%[2]s",
	     "location_text":{"text":"%[4]s"},"listing_price":{"amount":"%[1]s","currency":"TWD"}}}}}],
	 "comet_sections":{"attached_story":null,"content":{"story":{"id":"x","post_id":"%[1]s",
	   "comet_sections":{"message":{"__typename":"Strategy","story":{"message":null}},
	     "message_container":{"story":{"message":{"text":"%[3]s"}}}}}}}}`,
		postID, itemID, body, place, created)
}

func page(chunks ...string) string {
	var b strings.Builder
	b.WriteString("<html><body>")
	for _, c := range chunks {
		b.WriteString(`<script type="application/json" data-sjs>{"result":{"data":` + c + `}}</script>`)
	}
	return b.String() + "</body></html>"
}

const (
	targetPost = "456"
	targetItem = "777"
	targetURL  = "https://www.facebook.com/groups/123/posts/456/"
	itemURL    = "https://www.facebook.com/commerce/listing/777/"
)

var (
	target = story(targetPost, targetItem, "目標內文", "甲市", 1700000001)
	other  = story("999", "888", "別人的內文", "乙市", 1700000002)
)

func assertTarget(t *testing.T, d Detail, ok bool) {
	t.Helper()
	if !ok || d.Description != "目標內文" || d.CreatedAt.Unix() != 1700000001 ||
		d.Location != "甲市" || d.Price != 456 {
		t.Errorf("取到的不是目標貼文：ok=%v %+v", ok, d)
	}
	if len(d.Photos) != 1 || !strings.Contains(d.Photos[0].URL, "456.jpg") {
		t.Errorf("照片不是目標貼文的：%+v", d.Photos)
	}
	if d.Permalink != targetURL {
		t.Errorf("Permalink = %q", d.Permalink)
	}
}

// 首頁動態的別人貼文排在目標前面。以前取全頁第一個欄位，存到的全是別人的。
// 主鍵可能是商品 ID 也可能是貼文 ID，兩種都要對得到。
func TestDetailPageIgnoresFeedStoriesBeforeTarget(t *testing.T) {
	doc := page(other, target)
	for _, id := range []string{targetItem, targetPost} {
		d, ok := DetailPage(doc, id, targetURL, "123")
		assertTarget(t, d, ok)
	}
	d, ok := ListingPage(doc, targetPost)
	if !ok || d.Description != "目標內文" {
		t.Errorf("只給貼文 ID 也要對得到：ok=%v %+v", ok, d)
	}
}

// 目標還沒載入時要回報未就緒，不能拿先到的別篇頂替。
func TestDetailPageNotReadyUntilTargetAppears(t *testing.T) {
	// 目標的 ID 可能先出現在留言外掛之類的小物件裡，那還不算內容到了
	stub := `{"plugins":[{"__typename":"CommentComposerGroupMentionsPlugin","post_id":"456"}]}`
	for _, doc := range []string{page(other), page(other, stub)} {
		for _, link := range []string{targetURL, itemURL, ""} {
			for _, id := range []string{targetItem, targetPost} {
				if d, ok := DetailPage(doc, id, link, "123"); ok || d.Description != "" || len(d.Photos) != 0 {
					t.Errorf("id=%s link=%q：目標沒出現卻回報成功 %+v", id, link, d)
				}
			}
		}
	}
}

// 目標真的沒有文字時算成功，內文留空，不去借別篇的。
func TestDetailPageEmptyTargetStaysEmpty(t *testing.T) {
	empty := story(targetPost, targetItem, "", "甲市", 1700000001)
	d, ok := DetailPage(page(other, empty, other), targetItem, targetURL, "123")
	if !ok || d.Description != "" || d.CreatedAt.Unix() != 1700000001 {
		t.Errorf("ok=%v %+v", ok, d)
	}
}

// 分享別人的貼文、底下的留言，都包在目標貼文裡面，但不是它的內容。
func TestDetailPageExcludesSharedStoryAndComments(t *testing.T) {
	doc := page(`{"__typename":"Story","post_id":"456",
	 "attached_story":{"message":{"text":"被分享的內文"},"photo_image":{"uri":"https://scontent.test/shared.jpg","width":800,"height":800}},
	 "comments":[{"__typename":"Comment","photo_image":{"uri":"https://scontent.test/comment.jpg","width":800,"height":800}}],
	 "creation_time":1700000001}`)
	d, ok := DetailPage(doc, targetPost, targetURL, "123")
	if !ok || d.Description != "" || len(d.Photos) != 0 {
		t.Errorf("ok=%v %+v", ok, d)
	}
}

// 內文是任何人都能寫的，寫成 JSON 的樣子也不能冒充結構。
func TestDetailPageIgnoresLookalikeJSONInText(t *testing.T) {
	doc := page(story("999", "888", `{\"post_id\":\"456\",\"message\":{\"text\":\"假的\"},\"creation_time\":1}`, "乙市", 1700000002)) +
		`<div>{"post_id":"456","message":{"text":"假的"},"creation_time":1}</div>`
	if d, ok := DetailPage(doc, targetPost, targetURL, "123"); ok {
		t.Errorf("不該成功：%+v", d)
	}
}

func item(id, body, place string) string {
	return fmt.Sprintf(`{"target":{"__typename":"GroupCommerceProductItem","id":"%s",
	 "redacted_description":{"text":"%s"},"creation_time":1700000001,"location_text":{"text":"%s"},
	 "listing_photos":[{"id":"1","image":{"uri":"https://scontent.test/%s.jpg","width":800,"height":800}}]}}`, id, body, place, id)
}

// 商品頁這條路要照常能用，而且標明是別的商品、別篇貼文的不收。
func TestDetailPageCommerceListing(t *testing.T) {
	d, ok := DetailPage(page(other, item("888", "別的商品", "乙市"), item(targetItem, "目標商品", "甲市")), targetItem, itemURL, "123")
	if !ok || d.Description != "目標商品" || d.Location != "甲市" ||
		len(d.Photos) != 1 || !strings.Contains(d.Photos[0].URL, "777.jpg") {
		t.Errorf("ok=%v %+v", ok, d)
	}
	if d, ok := DetailPage(page(other, item("888", "別的商品", "乙市")), targetItem, itemURL, "123"); ok {
		t.Errorf("只有別的商品，不該成功：%+v", d)
	}
	// 商品真的沒有描述時，不去借首頁動態的內文
	if d, ok := DetailPage(page(other, item(targetItem, "", "甲市")), targetItem, itemURL, "123"); !ok || d.Description != "" {
		t.Errorf("ok=%v %+v", ok, d)
	}
	// 頁面沒標明描述屬於誰（舊頁型）：照舊收，但仍不收別篇貼文的欄位
	loose := `{"redacted_description":{"text":"目標商品"},"creation_time":1700000001}`
	if d, ok := DetailPage(page(other, loose), targetItem, itemURL, "123"); !ok || d.Description != "目標商品" ||
		d.CreatedAt.Unix() != 1700000001 || len(d.Photos) != 0 {
		t.Errorf("ok=%v %+v", ok, d)
	}
}

// 商品網址被導到貼文頁：用貼文裡附掛的商品 ID 找到那篇。
func TestDetailPageCommerceURLShowingPost(t *testing.T) {
	d, ok := DetailPage(page(other, target), targetItem, itemURL, "123")
	assertTarget(t, d, ok)
}
