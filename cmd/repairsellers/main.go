// repairsellers 用資料庫裡已存的 raw_html 重新解析賣家，更正 listings.seller_id。
//
// 2026-12 FB 把商品貼文的作者連結換了格式，舊解析器認不得：多數貼文沒有賣家，
// 少數記成了留言的人（docs/incidents/2026-12-25-seller-and-post-scope.md）。
//
// 只改 listings.seller_id 與 sellers。不動 notified_at、duplicate_of，
// 不送通知，也不連 Facebook。預設 dry run 只印統計，加 -apply 才寫入。
package main

import (
	"context"
	"flag"
	"fmt"
	"log"
	"os"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"golang.org/x/net/html"

	"fbwatch/internal/parse"
)

func main() {
	since := flag.String("since", "", "必填，RFC3339 時間；只處理 first_seen 在這之後的")
	apply := flag.Bool("apply", false, "實際寫入；沒加只印統計。先備份資料庫")
	flag.Parse()

	start, err := time.Parse(time.RFC3339, *since)
	if err != nil {
		log.Fatal("-since 要給明確的 RFC3339 時間，例如 2026-12-01T00:00:00+08:00")
	}
	dsn := os.Getenv("FBWATCH_DSN")
	if dsn == "" {
		log.Fatal("請設定 FBWATCH_DSN")
	}
	ctx := context.Background()
	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		log.Fatal("FBWATCH_DSN 格式不對") // 不印 err，裡面可能帶著連線字串
	}
	defer pool.Close()

	s, err := repair(ctx, pool, start, *apply)
	if err != nil {
		log.Fatalf("失敗，沒有寫入任何資料: %v", err)
	}
	fmt.Println(s)
	if !*apply {
		fmt.Println("dry run，沒有寫入（加 -apply 才會寫）")
	}
}

type stats struct {
	checked    int
	filled     int // 原本沒有賣家
	corrected  int // 原本記成別人
	unchanged  int
	unresolved int // 解析不出，保留原值
	kept       int // 解析不出的裡面，原本就有值的
}

func (s stats) String() string {
	return fmt.Sprintf("檢查 %d；補上 %d；更正 %d；不變 %d；解析不出 %d（其中 %d 則原本有值，保留）",
		s.checked, s.filled, s.corrected, s.unchanged, s.unresolved, s.kept)
}

type change struct{ listing, old, seller, name string }

// repair 在單一 transaction 裡完成全部讀寫：要嘛全部更正，要嘛一筆都沒動。
func repair(ctx context.Context, pool *pgxpool.Pool, since time.Time, apply bool) (stats, error) {
	opts := pgx.TxOptions{AccessMode: pgx.ReadOnly} // dry run 由資料庫保證寫不進去
	if apply {
		opts.AccessMode = pgx.ReadWrite
	}
	tx, err := pool.BeginTx(ctx, opts)
	if err != nil {
		return stats{}, err
	}
	defer func() { _ = tx.Rollback(ctx) }() // 已經 commit 的話這裡是 no-op

	s, changes, err := plan(ctx, tx, since)
	if err != nil || !apply {
		return s, err
	}
	for _, c := range changes {
		// 舊 raw_html 裡的名字可能已經過時，只補空的，不蓋掉現有的
		if _, err := tx.Exec(ctx, `
			INSERT INTO sellers (id, name) VALUES ($1, NULLIF($2, ''))
			ON CONFLICT (id) DO UPDATE SET name = COALESCE(NULLIF(sellers.name, ''), EXCLUDED.name)`,
			c.seller, c.name); err != nil {
			return stats{}, fmt.Errorf("登記賣家（貼文 %s）: %w", c.listing, err)
		}
		tag, err := tx.Exec(ctx, `
			UPDATE listings SET seller_id = $2
			WHERE id = $1 AND COALESCE(seller_id, '') = $3`, c.listing, c.seller, c.old)
		if err != nil {
			return stats{}, fmt.Errorf("更新貼文 %s: %w", c.listing, err)
		}
		if tag.RowsAffected() != 1 {
			return stats{}, fmt.Errorf("貼文 %s 的賣家在執行期間被別人改過，請重跑", c.listing)
		}
	}
	return s, tx.Commit(ctx)
}

func plan(ctx context.Context, tx pgx.Tx, since time.Time) (stats, []change, error) {
	rows, err := tx.Query(ctx, `
		SELECT id, group_id, COALESCE(seller_id, ''), COALESCE(raw_html, '')
		FROM listings WHERE first_seen >= $1 ORDER BY id`, since)
	if err != nil {
		return stats{}, nil, err
	}
	defer rows.Close()

	var s stats
	var changes []change
	for rows.Next() {
		var c change
		var group, raw string
		if err := rows.Scan(&c.listing, &group, &c.old, &raw); err != nil {
			return stats{}, nil, err
		}
		s.checked++
		c.seller, c.name = seller(raw, group, c.listing)
		switch c.seller {
		case "":
			s.unresolved++
			if c.old != "" {
				s.kept++
			}
			continue
		case c.old:
			s.unchanged++
			continue
		}
		if c.old == "" {
			s.filled++
		} else {
			s.corrected++
		}
		changes = append(changes, c)
	}
	return s, changes, rows.Err()
}

// seller 重新解析一則存下來的卡片。卡片對不上這則貼文就當作解析不出。
func seller(raw, group, listingID string) (id, name string) {
	root, err := html.Parse(strings.NewReader(raw))
	if err != nil {
		return "", ""
	}
	for _, l := range parse.ArticlesForGroup(root, group) {
		if l.ID == listingID {
			return l.SellerID, l.SellerName
		}
	}
	return "", ""
}
