package parse

import (
	"strings"
	"testing"

	"golang.org/x/net/html"
)

// 最小化的貼文單元，結構取自 2026-09-20 的實際 DOM。
// 不用整頁 dump 當 fixture：那是 4MB，而且會把不相關的改版變成測試雜訊。
func article(listingID, sellerID, body, ntTag string) string {
	nt := ""
	if ntTag != "" {
		nt = `<span>NT$` + ntTag + `</span>`
	}
	return `<div data-virtualized="false">
	  <div><a href="/groups/100000000000001/user/` + sellerID + `/">賣家</a></div>
	  <div data-ad-rendering-role="story_message"><div dir="auto">` + body + `</div></div>
	  ` + nt + `
	  <a href="/commerce/listing/` + listingID + `/?ref=share_attachment&amp;__cft__[0]=abc">查看商品</a>
	</div>`
}

func mustParse(t *testing.T, frag string) *html.Node {
	t.Helper()
	doc, err := html.Parse(strings.NewReader("<html><body>" + frag + "</body></html>"))
	if err != nil {
		t.Fatal(err)
	}
	return doc
}

func parseHTML(t *testing.T, frag string) []Listing {
	t.Helper()
	return Articles(mustParse(t, frag))
}

func TestArticlesExtractsListing(t *testing.T) {
	got := parseHTML(t, article("5000000000000002", "900000000000001", "一張三百，要的請密我", "300"))
	if len(got) != 1 {
		t.Fatalf("應解析出 1 則，實得 %d", len(got))
	}
	l := got[0]
	if l.ID != "5000000000000002" {
		t.Errorf("ID = %q", l.ID)
	}
	if l.SellerID != "900000000000001" {
		t.Errorf("SellerID = %q", l.SellerID)
	}
	if l.Price != 300 {
		t.Errorf("Price = %d, want 300（來自內文的中文數字）", l.Price)
	}
	if l.Status != StatusSelling {
		t.Errorf("Status = %q", l.Status)
	}
	if l.Permalink != "https://www.facebook.com/commerce/listing/5000000000000002/" {
		t.Errorf("Permalink = %q", l.Permalink)
	}
}

// role="article" 是 FB 的載入骨架，不是貼文。誤用它當錨點會解析出 0 則，
// 而且是靜默失敗 —— 沒有錯誤，只是永遠沒有結果。
func TestArticlesIgnoresLoadingSkeleton(t *testing.T) {
	skeleton := `<div role="article"><div aria-label="載入中……" role="status"
	   data-visualcompletion="loading-state"></div></div>`
	if got := parseHTML(t, skeleton); len(got) != 0 {
		t.Fatalf("載入骨架不應被當成貼文，實得 %d 則", len(got))
	}
}

func TestArticlesPrefersBodyOverNTTag(t *testing.T) {
	// 實際案例：徵求貼文把 NT$ 填成 9999 佔位，真實出價寫在內文
	got := parseHTML(t, article("5000000000000003", "500000000000001",
		"誠心收購 周邊小物 狀況佳 第11版 特典卡兩套組500 匯款後超商取貨+60元", "9,999"))
	if len(got) != 1 {
		t.Fatalf("應解析出 1 則，實得 %d", len(got))
	}
	if got[0].Price != 500 {
		t.Errorf("Price = %d, want 500（內文優先，不可用 NT$9999）", got[0].Price)
	}
	if got[0].NTTag != 9999 {
		t.Errorf("NTTag = %d, want 9999", got[0].NTTag)
	}
	if got[0].Status != StatusWanted {
		t.Errorf("Status = %q, want wanted", got[0].Status)
	}
}

func TestArticlesFallsBackToNTTag(t *testing.T) {
	// 實際案例：內文沒有任何數字，但賣家在 NT$ 欄位填了願付價
	got := parseHTML(t, article("5000000000000001", "100000000000009",
		"誠徵！若有意釋出者請私訊我，萬分感謝～", "4,850"))
	if len(got) != 1 {
		t.Fatalf("應解析出 1 則，實得 %d", len(got))
	}
	if got[0].Price != 4850 {
		t.Errorf("Price = %d, want 4850（內文無數字時退回 NT$）", got[0].Price)
	}
	if got[0].Status != StatusWanted {
		t.Errorf("Status = %q, want wanted", got[0].Status)
	}
}

func TestArticlesNeverFallsBackToSentinel(t *testing.T) {
	got := parseHTML(t, article("999", "100000000000009", "有人要嗎", "9,999"))
	if len(got) != 1 {
		t.Fatalf("應解析出 1 則，實得 %d", len(got))
	}
	if got[0].Price != -1 {
		t.Errorf("Price = %d, want -1（9999 是佔位值，不可當價格）", got[0].Price)
	}
}

func TestArticlesMarksTruncated(t *testing.T) {
	got := parseHTML(t, article("1", "2", "很長的內容…… 查看更多", "100"))
	if len(got) != 1 {
		t.Fatalf("應解析出 1 則，實得 %d", len(got))
	}
	if !got[0].Truncated {
		t.Error("含「查看更多」應標記為截斷，否則完整內文永遠不會被補抓")
	}
	if strings.Contains(got[0].Text, "查看更多") {
		t.Errorf("截斷標記不應留在內文中: %q", got[0].Text)
	}
}

func TestArticlesCapturesRawHTML(t *testing.T) {
	got := parseHTML(t, article("1", "2", "測試", "100"))
	if len(got) != 1 {
		t.Fatalf("應解析出 1 則，實得 %d", len(got))
	}
	if !strings.Contains(got[0].RawHTML, "data-virtualized") {
		t.Error("RawHTML 應保留容器本身，供解析器改版後重跑")
	}
}

// Messenger 的聊天視窗也是虛擬列表，同樣帶 data-virtualized。
// 2026-09-20 實測：一段私人對話被當成貼文抓走並送進 Discord。
// 沒有 listing／post permalink 的東西就不是社團貼文，必須丟掉。
func TestArticlesRejectsContainerWithoutListingID(t *testing.T) {
	chat := `<div data-virtualized="false">
	   <div data-ad-rendering-role="story_message"><div dir="auto">好啦沒關係 輸入，訊息已在上午12:07由Karen傳送：好啦沒關係</div></div>
	 </div>`
	if got := parseHTML(t, chat); len(got) != 0 {
		t.Fatalf("沒有 listing ID 的容器不該被當成貼文（會洩漏私人訊息），實得 %d 則: %q",
			len(got), got[0].Text)
	}
}

func TestArticlesRejectsTextOnlyContainer(t *testing.T) {
	frag := `<div data-virtualized="false"><div dir="auto">一些不相干的介面文字</div></div>`
	if got := parseHTML(t, frag); len(got) != 0 {
		t.Fatalf("純文字容器不該被當成貼文，實得 %d 則", len(got))
	}
}

// href 可能相對也可能絕對。無條件補前綴會產生
// https://www.facebook.comhttps://www.facebook.com/... 這種壞網址，
// 而且只在後續抓取時表現為逾時，離成因很遠。
func TestPermalinkHandlesAbsoluteAndRelativeHref(t *testing.T) {
	cases := []struct{ href, want string }{
		{"/groups/1/posts/2/?x=1", "https://www.facebook.com/groups/1/posts/2/"},
		{"https://www.facebook.com/groups/1/posts/2/?x=1", "https://www.facebook.com/groups/1/posts/2/"},
	}
	for _, c := range cases {
		frag := `<div data-virtualized="false">
		   <div data-ad-rendering-role="story_message"><div dir="auto">測試</div></div>
		   <a href="` + c.href + `">貼文</a>
		 </div>`
		got := parseHTML(t, frag)
		if len(got) != 1 {
			t.Fatalf("href=%q 應解析出 1 則，實得 %d", c.href, len(got))
		}
		if got[0].Permalink != c.want {
			t.Errorf("href=%q → %q, want %q", c.href, got[0].Permalink, c.want)
		}
	}
}

// 2026-12 的商品卡片：作者連結是 marketplace/profile，留言在卡片裡面，連結仍是舊格式。ID 與名字都是編的。
func cardWithComment(authorLinks string) string {
	comment := `<div role="article" aria-label="留言者的留言1小時前">
	  <a href="/groups/1/user/222/?__cft__=x">留言者</a></div>`
	return `<div data-virtualized="false">` + authorLinks + `
	  <div data-ad-rendering-role="story_message"><div dir="auto">出售 <a href="/groups/1/user/333/">被標記的人</a></div></div>
	  <a href="/commerce/listing/777/?ref=x">查看商品</a>` + comment + `</div>`
}

func TestSellerFromMarketplaceProfileLink(t *testing.T) {
	for name, links := range map[string]string{
		"新格式": `<a href="/marketplace/profile/111/?product_id=777&amp;__cft__=x"></a>
		         <a href="/marketplace/profile/111/?product_id=777&amp;__cft__=x">作者</a>`,
		"新格式，姓名連結仍是舊的": `<a href="/marketplace/profile/111/?product_id=777"></a>
		         <a href="/groups/1/user/111/">作者</a>`,
		"舊格式": `<a href="/groups/1/user/111/"></a><a href="/groups/1/user/111/">作者</a>`,
		"新格式優先": `<a href="/groups/1/user/444/">管理員</a>
		         <a href="/marketplace/profile/111/?product_id=777">作者</a>`,
	} {
		got := parseHTML(t, cardWithComment(links))
		if len(got) != 1 || got[0].SellerID != "111" || got[0].SellerName != "作者" {
			t.Errorf("%s：%+v", name, got)
		}
	}
}

// 找不到作者就留空，不能拿留言者或內文 tag 的人頂替；名字也一樣。
func TestSellerNeverTakenFromCommentsOrBody(t *testing.T) {
	if got := parseHTML(t, cardWithComment("")); len(got) != 1 || got[0].SellerID != "" || got[0].SellerName != "" {
		t.Errorf("沒有作者連結卻有賣家：%+v", got)
	}
	noName := cardWithComment(`<a href="/marketplace/profile/111/?product_id=777"></a>`)
	if got := parseHTML(t, noName); len(got) != 1 || got[0].SellerID != "111" || got[0].SellerName != "" {
		t.Errorf("名字取自別人：%+v", got)
	}
}

// 卡片自己、或包住整篇的那層也可能是 role="article"，那不是留言。
func TestSellerWhenCardItselfIsAnArticle(t *testing.T) {
	card := cardWithComment(`<a href="/groups/1/user/111/">作者</a>`)
	root := strings.Replace(card, `<div data-virtualized="false">`, `<div data-virtualized="false" role="article">`, 1)
	wrapped := `<div data-virtualized="false"><div role="article">` + card + `</div></div>`
	for _, frag := range []string{root, wrapped} {
		if got := parseHTML(t, frag); len(got) != 1 || got[0].SellerID != "111" || got[0].SellerName != "作者" {
			t.Errorf("%+v", got)
		}
	}
}
