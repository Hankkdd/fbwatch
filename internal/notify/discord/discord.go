// Package discord 將輪詢來源的通知轉成 Discord 訊息。
package discord

import (
	"context"
	"fmt"
	"sync"
	"time"

	"fbwatch/internal/notify"
	"fbwatch/internal/watch"
)

// colors 按「要不要馬上看」分層：能買的亮、已經沒了的灰。
var colors = map[string]int{
	"new":     0x2ECC71, // 綠
	"relist":  0x1ABC9C, // 青
	"restock": 0x3498DB, // 藍
	"price":   0xE67E22, // 橘
	"soldout": 0x95A5A6, // 灰
	"removed": 0x7F8C8D, // 深灰
}

const colorFallback = 0x546E7A

// Channel 把通知送到一個 Discord webhook。
type Channel struct {
	dc       *notify.Discord
	summonID string
	mu       sync.Mutex // 各來源共用一個 webhook，輪流送才守得住它的速率限制
}

// New 建立管道。summonID 是比價 bot 的 Discord 使用者 ID，空字串代表不召喚。
func New(url, summonID string) *Channel {
	return &Channel{dc: notify.NewDiscord(url), summonID: summonID}
}

func (c *Channel) Enabled() bool { return c != nil && c.dc.Enabled() }

func (c *Channel) SendStatus(ctx context.Context, msg string) error { return c.dc.Send(ctx, msg) }

// SendChange 送出一則後停一秒再放下一則，因為 Discord webhook 有速率限制。
func (c *Channel) SendChange(ctx context.Context, n watch.Notification) error {
	msg, id := message(n), ""
	if c.summonID != "" && n.Important {
		id = c.summonID
		msg = notify.WithMention(msg, id)
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if err := c.dc.SendEmbedMentioning(ctx, msg, card(n), id); err != nil {
		return err
	}
	time.Sleep(time.Second)
	return nil
}

// message 是卡片上方那段文字，也是手機推播看到的。
//
// 稱呼與「發生什麼」都短，放同一行；長的商品名稱獨佔一行，手機寬度下才不會亂折行。
//
// 網址放最後一行，用 <> 包住讓 Discord 不要另外長預覽。卡片標題上已經有連結，
// 但比價 bot 讀被回覆的訊息時只看得到這段文字，看不到卡片 ——
// 沒有這行它就不知道是哪個賣場、哪一件。
func message(n watch.Notification) string {
	s := fmt.Sprintf("%s　%s\n%s", n.ShopName, n.Summary, n.Title)
	if n.URL != "" {
		s += "\n<" + n.URL + ">"
	}
	return s
}

// card 把變動排成卡片。來源的連結可能只能指到賣場，認商品靠圖最快。
//
// 還買得到的用大圖（看得清楚才決定要不要搶），已經沒了的用小圖
// （那只是「有人買走了」的動態，不值得佔滿整個頻道）。
func card(n watch.Notification) notify.Embed {
	color, ok := colors[n.Kind]
	if !ok {
		color = colorFallback
	}
	e := notify.Embed{Title: n.Title, URL: n.URL, Description: n.Body, Color: color, Author: &notify.EmbedAuthor{Name: n.ShopName}}
	if n.ImageURL != "" {
		if n.Available {
			e.Image = &notify.EmbedImage{URL: n.ImageURL}
		} else {
			e.Thumbnail = &notify.EmbedImage{URL: n.ImageURL}
		}
	}
	return e
}
