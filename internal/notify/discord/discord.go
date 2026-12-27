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

type Channel struct {
	dc       *notify.Discord
	summonID string
	mu       sync.Mutex
}

func New(url, summonID string) *Channel {
	return &Channel{dc: notify.NewDiscord(url), summonID: summonID}
}
func (c *Channel) Enabled() bool                                    { return c != nil && c.dc.Enabled() }
func (c *Channel) SendStatus(ctx context.Context, msg string) error { return c.dc.Send(ctx, msg) }
func message(n watch.Notification) string {
	s := fmt.Sprintf("%s　%s\n%s", n.ShopName, n.Summary, n.Title)
	if n.URL != "" {
		s += "\n<" + n.URL + ">"
	}
	return s
}
func card(n watch.Notification) notify.Embed {
	colors := map[string]int{"new": 0x2ECC71, "relist": 0x1ABC9C, "restock": 0x3498DB, "price": 0xE67E22, "soldout": 0x95A5A6, "removed": 0x7F8C8D}
	color, ok := colors[n.Kind]
	if !ok {
		color = 0x546E7A
	}
	e := notify.Embed{Title: n.Title, URL: n.URL, Description: n.Body, Color: color, Author: &notify.EmbedAuthor{Name: n.ShopName}}
	if n.ImageURL != "" {
		if n.Important {
			e.Image = &notify.EmbedImage{URL: n.ImageURL}
		} else {
			e.Thumbnail = &notify.EmbedImage{URL: n.ImageURL}
		}
	}
	return e
}
func (c *Channel) SendChange(ctx context.Context, n watch.Notification) error {
	msg, id := message(n), ""
	if c.summonID != "" && n.Summon {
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
