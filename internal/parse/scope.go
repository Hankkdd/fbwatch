package parse

import (
	"encoding/json"
	"strings"

	"golang.org/x/net/html"
)

// notOurs 標記「確定不屬於任何可辨識的貼文」的區塊：留言、沒有 post_id 的分享貼文。
// 空字串則是「頁面沒說屬於誰」，兩者不能混為一談。
const notOurs = "-"

// jsonSpan 是內嵌 JSON 裡一個帶身分的物件在文件中的範圍。
type jsonSpan struct {
	start, end int
	post       string // post_id，或 notOurs
	item       string // 商品 ID
}

// ownership 回答「文件的這個位置屬於哪篇貼文、哪個商品」。
//
// 貼文頁的內嵌 JSON 除了目標貼文，還夾帶首頁動態、推薦等別人的完整貼文，
// 欄位名稱一模一樣，先後順序也不固定。唯一可靠的歸屬是 JSON 的巢狀結構：
// 欄位屬於包住它、最內層、帶身分的那個物件。
type ownership []jsonSpan

func (o ownership) post(pos int) string {
	return o.innermost(pos, func(s jsonSpan) string { return s.post })
}

func (o ownership) item(pos int) string {
	return o.innermost(pos, func(s jsonSpan) string { return s.item })
}

func (o ownership) innermost(pos int, id func(jsonSpan) string) string {
	best, size := "", 0
	for _, s := range o {
		if id(s) == "" || pos < s.start || pos >= s.end {
			continue
		}
		if n := s.end - s.start; best == "" || n < size {
			best, size = id(s), n
		}
	}
	return best
}

func (o ownership) hasPost(id string) bool {
	for _, s := range o {
		if s.post == id {
			return true
		}
	}
	return false
}

// scanOwnership 掃過所有 application/json 的 script。只看 JSON，不看畫面文字：
// 貼文內文是任何人都能寫的，不能讓它冒充結構。
func scanOwnership(doc string) ownership {
	var out ownership
	z := html.NewTokenizer(strings.NewReader(doc))
	for pos, inJSON := 0, false; ; {
		tt := z.Next()
		start := pos
		pos += len(z.Raw())
		switch tt {
		case html.ErrorToken:
			return out
		case html.StartTagToken:
			tok := z.Token()
			inJSON = false
			if tok.Data == "script" {
				for _, a := range tok.Attr {
					inJSON = inJSON || (a.Key == "type" && a.Val == "application/json")
				}
			}
		case html.TextToken:
			if inJSON {
				out = append(out, scanJSON(doc[start:pos], start)...)
			}
		default:
			inJSON = false
		}
	}
}

// scanJSON 找出一段（可能是多份相連的）JSON 裡帶身分的物件。base 是它在文件裡的起點。
func scanJSON(src string, base int) []jsonSpan {
	w := jsonWalker{dec: json.NewDecoder(strings.NewReader(src)), base: base}
	for w.value("") == nil {
	}
	return w.spans
}

type jsonWalker struct {
	dec   *json.Decoder
	base  int
	spans []jsonSpan
}

// value 讀掉一個 JSON 值。key 是它在父物件裡的欄位名。
func (w *jsonWalker) value(key string) error {
	tok, err := w.dec.Token()
	if err != nil {
		return err
	}
	switch tok {
	case json.Delim('{'):
		return w.object(key)
	case json.Delim('['):
		for w.dec.More() {
			if err := w.value(""); err != nil {
				return err
			}
		}
		_, err = w.dec.Token()
	}
	return err
}

func (w *jsonWalker) object(key string) error {
	start := w.base + int(w.dec.InputOffset()) - 1
	id := map[string]string{}
	for w.dec.More() {
		tok, err := w.dec.Token()
		if err != nil {
			return err
		}
		k, _ := tok.(string)
		switch k {
		case "post_id", "id", "__typename", "__isMarketplaceListingRenderable":
			// 這幾個一定是純量；萬一不是，解碼器照樣吃掉整個值，只是當作沒有
			var v any
			if err := w.dec.Decode(&v); err != nil {
				return err
			}
			id[k], _ = v.(string)
		default:
			if err := w.value(k); err != nil {
				return err
			}
		}
	}
	if _, err := w.dec.Token(); err != nil {
		return err
	}
	s := jsonSpan{start: start, end: w.base + int(w.dec.InputOffset()), post: id["post_id"]}
	if s.post == "" && (id["__typename"] == "Comment" || key == "attached_story") {
		s.post = notOurs
	}
	if id["__typename"] == "GroupCommerceProductItem" || id["__isMarketplaceListingRenderable"] != "" {
		s.item = id["id"]
	}
	if s.post != "" || s.item != "" {
		w.spans = append(w.spans, s)
	}
	return nil
}
