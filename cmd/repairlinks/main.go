// repairlinks repairs stored commerce notification links without sending or
// editing Discord messages. Default is a dry run; -apply requires a DB backup.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log"
	"os"
	"strings"
	"time"

	"github.com/go-rod/rod"
	"github.com/go-rod/rod/lib/launcher"
	"github.com/jackc/pgx/v5/pgxpool"
	"golang.org/x/net/html"

	"fbwatch/internal/browser"
	"fbwatch/internal/notify"
	"fbwatch/internal/parse"
	"fbwatch/internal/store"
)

func main() {
	log.SetFlags(log.LstdFlags)
	since := flag.String("since", "", "required RFC3339 lower bound for first_seen")
	apply := flag.Bool("apply", false, "write repairs; make a backup and pause collector first")
	interval := flag.Duration("interval", 15*time.Second, "gap between Facebook requests")
	snapshot := flag.String("snapshot", "", "offline feed HTML to validate; does not connect to DB or Chrome")
	group := flag.String("group", "", "group ID for offline snapshot validation")
	flag.Parse()
	if *snapshot != "" {
		data, err := os.ReadFile(*snapshot)
		if err != nil {
			log.Fatal(err)
		}
		root, err := html.Parse(strings.NewReader(string(data)))
		if err != nil {
			log.Fatal(err)
		}
		for _, l := range parse.ArticlesForGroup(root, *group) {
			fmt.Printf("id=%s link=%s\n%s\n", l.ID, l.Permalink,
				notify.PostMessage(notify.Post{Title: l.Title, Body: l.Text, Permalink: l.Permalink}))
		}
		return
	}
	start, err := time.Parse(time.RFC3339, *since)
	if err != nil {
		log.Fatal("-since must be an explicit RFC3339 timestamp")
	}
	if *interval < 5*time.Second {
		log.Fatal("-interval must be at least 5s")
	}
	ctx := context.Background()
	pool, err := pgxpool.New(ctx, os.Getenv("FBWATCH_DSN"))
	if err != nil {
		log.Fatal("database connection configuration is invalid")
	}
	defer pool.Close()
	rows, err := pool.Query(ctx, `SELECT id,group_id,permalink,COALESCE(raw_html,''),COALESCE(title,'')
	 FROM listings WHERE first_seen >= $1 AND permalink LIKE 'https://www.facebook.com/commerce/listing/%'
	 ORDER BY first_seen DESC`, start)
	if err != nil {
		log.Fatal(err)
	}
	type item struct{ id, group, link, raw, title string }
	var items []item
	for rows.Next() {
		var i item
		if err := rows.Scan(&i.id, &i.group, &i.link, &i.raw, &i.title); err != nil {
			log.Fatal(err)
		}
		items = append(items, i)
	}
	if err := rows.Err(); err != nil {
		log.Fatal(err)
	}
	rows.Close()
	// Also builds on older branches that do not yet expose browser.Connect.
	chrome := rod.New().ControlURL(launcher.MustResolveURL("http://127.0.0.1:9222")).MustConnect().NoDefaultDevice()
	sess := browser.NewSession(chrome)
	failed := 0
	for n, i := range items {
		if n > 0 {
			time.Sleep(*interval)
		}
		page, doc, err := sess.LoadPage(i.link, 60*time.Second, func(doc string) bool {
			return strings.Contains(doc, "redacted_description") || strings.Contains(doc, `"message":{"text"`)
		})
		browser.ClosePage(page)
		if err != nil {
			if errors.Is(err, browser.ErrSessionInvalid) {
				log.Fatalf("stopped on %s: %v", i.id, err)
			}
			log.Printf("unavailable %s: %v; left unchanged", i.id, err)
			failed++
			continue
		}
		d, ok := parse.ListingPageInGroup(doc, i.id, i.group)
		link := parse.GroupPostPermalink(d.Permalink, i.group)
		if !ok || link == "" {
			log.Printf("unresolved %s", i.id)
			failed++
			continue
		}
		root, err := html.Parse(strings.NewReader(i.raw))
		if err != nil {
			log.Fatal(err)
		}
		body := ""
		found := false
		for _, l := range parse.ArticlesForGroup(root, i.group) {
			if l.ID == i.id {
				body = l.Text
				found = true
				break
			}
		}
		if !found {
			log.Printf("no matching raw article %s", i.id)
			failed++
			continue
		}
		if *apply {
			tag, err := pool.Exec(ctx, `UPDATE listings SET permalink=$2, body_feed=$3, parser_version=$6,
			 feed_key=NULLIF($4,''),
			 content_key=CASE WHEN body IS NULL THEN NULLIF($4,'') ELSE content_key END
			 WHERE id=$1 AND permalink=$5`, i.id, link, body, store.ContentKey(i.title, body), i.link, store.ParserVersion)
			if err != nil {
				log.Fatal(err)
			}
			if tag.RowsAffected() != 1 {
				log.Fatal("concurrent change: stopped before overwriting ", i.id)
			}
		}
		log.Printf("[%d/%d] apply=%v %s -> %s", n+1, len(items), *apply, i.id, link)
	}
	if failed > 0 {
		log.Fatalf("%d unresolved rows; left unchanged", failed)
	}
	log.Printf("completed %d repairs; apply=%v; notification timestamps and IDs preserved", len(items), *apply)
}
