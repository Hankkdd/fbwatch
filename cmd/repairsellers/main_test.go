package main

import (
	"context"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"fbwatch/internal/storetest"
)

// 編出來的卡片：作者 111 用新格式的連結，留言者 222 在卡片裡。
func card(listingID, authorLink string) string {
	return `<div data-virtualized="false">` + authorLink +
		`<div data-ad-rendering-role="story_message">出售</div>
		 <a href="/commerce/listing/` + listingID + `/">查看</a>
		 <div role="article"><a href="/groups/1/user/222/">留言者</a></div></div>`
}

const authorLink = `<a href="/marketplace/profile/111/?product_id=1">作者</a>`

type row struct{ seller, name, notified, duplicate string }

func snapshot(t *testing.T, db *pgxpool.Pool) map[string]row {
	t.Helper()
	rows, err := db.Query(context.Background(), `
		SELECT l.id, COALESCE(l.seller_id, ''), COALESCE(s.name, ''),
		       COALESCE(l.notified_at::text, ''), COALESCE(l.duplicate_of, '')
		FROM listings l LEFT JOIN sellers s ON s.id = l.seller_id`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	out := map[string]row{}
	for rows.Next() {
		var id string
		var r row
		if err := rows.Scan(&id, &r.seller, &r.name, &r.notified, &r.duplicate); err != nil {
			t.Fatal(err)
		}
		out[id] = r
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return out
}

func TestRepair(t *testing.T) {
	_, db := storetest.New(t)
	ctx := context.Background()
	since := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)

	if _, err := db.Exec(ctx, `INSERT INTO sellers (id, name) VALUES ('111', NULL), ('222', '留言者'), ('555', '原有名字')`); err != nil {
		t.Fatal(err)
	}
	for _, l := range []struct {
		id, seller, raw string
		seen            time.Time
	}{
		{"1", "", card("1", authorLink), since},
		{"2", "222", card("2", authorLink), since.Add(time.Hour)},
		{"3", "111", card("3", authorLink), since.Add(time.Hour)},
		{"4", "222", card("4", ""), since.Add(time.Hour)},                                                      // 沒有作者連結
		{"5", "", card("999", authorLink), since.Add(time.Hour)},                                               // 卡片不是這一則
		{"6", "", card("6", `<a href="/marketplace/profile/555/?product_id=6"></a>`), since.Add(time.Hour)},    // 名字空白
		{"7", "", card("7", `<a href="/marketplace/profile/555/?product_id=7">新名字</a>`), since.Add(time.Hour)}, // 已有名字
		{"8", "222", card("8", authorLink), since.Add(-time.Second)},                                           // 太早，不處理
	} {
		if _, err := db.Exec(ctx, `
			INSERT INTO listings (id, group_id, seller_id, status, raw_html, first_seen, last_seen, parser_version, notified_at, duplicate_of)
			VALUES ($1, '1', NULLIF($2,''), 'selling', $3, $4, $4, 2, $4, 'keep')`, l.id, l.seller, l.raw, l.seen); err != nil {
			t.Fatal(err)
		}
	}
	before := snapshot(t, db)
	want := stats{checked: 7, filled: 3, corrected: 1, unchanged: 1, unresolved: 2, kept: 1}

	got, err := repair(ctx, db, since, false)
	if err != nil || got != want {
		t.Fatalf("dry run = %+v, %v；要 %+v", got, err, want)
	}
	for id, r := range snapshot(t, db) {
		if r != before[id] {
			t.Errorf("dry run 改了 %s：%+v → %+v", id, before[id], r)
		}
	}

	// 中途失敗就整個還原
	if _, err := db.Exec(ctx, `ALTER TABLE listings ADD CONSTRAINT block CHECK (id <> '7' OR seller_id IS NULL)`); err != nil {
		t.Fatal(err)
	}
	if _, err := repair(ctx, db, since, true); err == nil {
		t.Fatal("寫入被擋時要回報錯誤")
	}
	for id, r := range snapshot(t, db) {
		if r != before[id] {
			t.Errorf("失敗後 %s 沒有還原：%+v → %+v", id, before[id], r)
		}
	}
	if _, err := db.Exec(ctx, `ALTER TABLE listings DROP CONSTRAINT block`); err != nil {
		t.Fatal(err)
	}

	if got, err := repair(ctx, db, since, true); err != nil || got != want {
		t.Fatalf("apply = %+v, %v；要 %+v", got, err, want)
	}
	after := snapshot(t, db)
	for id, w := range map[string]struct{ seller, name string }{
		"1": {"111", "作者"}, "2": {"111", "作者"}, "3": {"111", "作者"},
		"4": {"222", "留言者"}, "5": {"", ""},
		"6": {"555", "原有名字"}, "7": {"555", "原有名字"}, "8": {"222", "留言者"},
	} {
		r := after[id]
		if r.seller != w.seller || r.name != w.name {
			t.Errorf("%s：賣家 %q %q，要 %q %q", id, r.seller, r.name, w.seller, w.name)
		}
		if r.notified != before[id].notified || r.duplicate != before[id].duplicate {
			t.Errorf("%s 的通知狀態被動到：%+v → %+v", id, before[id], r)
		}
	}

	// 再跑一次不會有新的變動
	if again, err := repair(ctx, db, since, true); err != nil || again.filled+again.corrected != 0 {
		t.Errorf("重跑 = %+v, %v", again, err)
	}
}
