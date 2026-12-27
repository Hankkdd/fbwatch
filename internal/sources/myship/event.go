package myship

import (
	"fmt"
	"strings"

	"fbwatch/internal/watch"
)

// ShopEvent 是一則變動裡排訊息要用的部分，跟資料表的形狀（eventRow）分開。
type ShopEvent struct {
	Kind     string // new | relist | price | restock | soldout | removed
	ShopName string
	ItemName string
	OldPrice int
	NewPrice int
	OldQty   int
	NewQty   int
	ShopURL  string
	ImageURL string
	Used     bool // 二手。新品是常態，不另外標
}

func (e ShopEvent) shop() string {
	if strings.TrimSpace(e.ShopName) == "" {
		return "賣場"
	}
	return e.ShopName
}

func (e ShopEvent) item() string {
	if strings.TrimSpace(e.ItemName) == "" {
		return "（無名稱）"
	}
	return e.ItemName
}

// tail 是「發生了什麼」那一小段。少了它，新上架與完售會長得一模一樣。
func (e ShopEvent) tail() string {
	switch e.Kind {
	case "new":
		return fmt.Sprintf("新上架 $%d", e.NewPrice)
	case "relist":
		return fmt.Sprintf("重新上架 $%d", e.NewPrice)
	case "price":
		arrow := "↓"
		if e.NewPrice > e.OldPrice {
			arrow = "↑"
		}
		return fmt.Sprintf("$%d %s $%d", e.OldPrice, arrow, e.NewPrice)
	case "restock":
		return fmt.Sprintf("補貨 $%d", e.NewPrice)
	case "soldout":
		return "完售"
	case "removed":
		return "已從賣場消失"
	default:
		return e.Kind
	}
}

// Notification 保留來源的變動資訊，交由通知管道決定呈現方式。
func (e ShopEvent) Notification() watch.Notification {
	summary := e.tail()
	if e.Used {
		summary += "（二手）"
	}
	available := e.Kind == "new" || e.Kind == "relist" || e.Kind == "restock" || e.Kind == "price"
	return watch.Notification{Title: e.item(), Body: e.description(), URL: e.ShopURL,
		ImageURL: e.ImageURL, ShopName: e.shop(), Summary: summary, Kind: e.Kind, Available: available}
}

// description 說明發生什麼，以及還剩幾件。
//
// 剩餘量要寫出來：賣貨便一件商品常常只有 1 件庫存，
// 「剩 1 件」跟「剩 8 件」決定的是要不要現在就下單。
func (e ShopEvent) description() string {
	parts := []string{e.tail()}
	switch e.Kind {
	case "soldout":
		if e.NewPrice > 0 {
			parts = []string{fmt.Sprintf("完售　原價 $%d", e.NewPrice)}
		}
	case "removed":
		// 不寫「賣家下架」—— 整件賣完也會被平台藏起來，之後補貨還會回來
		if e.OldPrice > 0 {
			parts = []string{fmt.Sprintf("已從賣場消失　原價 $%d", e.OldPrice)}
		}
	default:
		if e.NewQty > 0 {
			parts = append(parts, fmt.Sprintf("剩 %d 件", e.NewQty))
		}
	}
	return strings.Join(parts, "　")
}

// Summonable 回報這個變動值不值得叫比價 bot 來比價：只有現在買得到、而且沒有變貴的。
// 完售、下架、漲價都是動態，不是購買機會。
func (e ShopEvent) Summonable() bool {
	switch e.Kind {
	case "new", "relist", "restock":
		return true
	case "price":
		return e.NewPrice < e.OldPrice
	}
	return false
}
