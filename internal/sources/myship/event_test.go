package myship

import (
	"testing"
)

const url = "https://myship.7-11.com.tw/general/detail/GM26"
const img = "https://myship.7-11.com.tw/i/cgdm/GM26/a.jpg"

func ev(kind string) ShopEvent {
	return ShopEvent{
		Kind: kind, ShopName: "範例賣場", ItemName: "限量版海報",
		OldPrice: 1500, NewPrice: 1200, OldQty: 3, NewQty: 1,
		ShopURL: url, ImageURL: img,
	}
}

func TestShopEventSummonableOnlyWhenBuyable(t *testing.T) {
	for k, want := range map[string]bool{"new": true, "relist": true, "restock": true, "soldout": false, "removed": false} {
		if got := ev(k).Summonable(); got != want {
			t.Errorf("%s: Summonable = %v, want %v", k, got, want)
		}
	}
	down, up := ev("price"), ev("price")
	down.OldPrice, down.NewPrice = 1500, 1200
	up.OldPrice, up.NewPrice = 1200, 1500
	if !down.Summonable() || up.Summonable() {
		t.Error("降價要叫、漲價不叫")
	}
}

func TestNotificationContent(t *testing.T) {
	cases := []struct {
		kind, summary, body string
		important           bool
	}{
		{"new", "新上架 $1200", "新上架 $1200　剩 1 件", true},
		{"relist", "重新上架 $1200", "重新上架 $1200　剩 1 件", true},
		{"price", "$1500 ↓ $1200", "$1500 ↓ $1200　剩 1 件", true},
		{"restock", "補貨 $1200", "補貨 $1200　剩 1 件", true},
		{"soldout", "完售", "完售　原價 $1200", false},
		{"removed", "已從賣場消失", "已從賣場消失　原價 $1500", false},
	}
	for _, c := range cases {
		t.Run(c.kind, func(t *testing.T) {
			n := ev(c.kind).Notification()
			if n.Title != "限量版海報" || n.ShopName != "範例賣場" || n.URL != url || n.ImageURL != img || n.Kind != c.kind || n.Summary != c.summary || n.Body != c.body || n.Important != c.important {
				t.Errorf("內容不符: %+v", n)
			}
		})
	}
}
