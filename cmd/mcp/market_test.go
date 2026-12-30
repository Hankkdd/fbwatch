package main

import (
	"context"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"fbwatch/internal/storetest"
)

func marketText(t *testing.T, tl *tools, in marketIn) string {
	t.Helper()
	res, _, err := tl.market(context.Background(), nil, in)
	if err != nil {
		t.Fatal(err)
	}
	return res.Content[0].(*mcp.TextContent).Text
}

// 真實事故：資料只收了五週，bot 查 365 天沒看到，就回「近一年社團無出售行情」。
func TestMarketStatesActualCoverage(t *testing.T) {
	_, pool := storetest.New(t)
	tl := &tools{db: pool}

	if out := marketText(t, tl, marketIn{Keywords: []string{"死翼騎士"}, Days: 365}); !strings.Contains(out, "還沒有任何資料") {
		t.Errorf("一筆都沒收過時要說沒有資料：%s", out)
	}

	// 16:30 UTC 是台灣時間隔天，起日要用台灣日期。
	if _, err := pool.Exec(context.Background(), `
		INSERT INTO listings (id, group_id, permalink, title, status, first_seen, last_seen, parser_version) VALUES
			('old', 'g', 'https://example.test/old', '無關', '', date_trunc('day', now(), 'UTC') - interval '35 days' + interval '16 hours 30 minutes', now(), 1),
			('new', 'g', 'https://example.test/new', '死翼騎士', '', now(), now(), 1)`); err != nil {
		t.Fatal(err)
	}
	var day string
	if err := pool.QueryRow(context.Background(),
		`SELECT to_char(min(first_seen) AT TIME ZONE 'Asia/Taipei', 'YYYY-MM-DD') FROM listings`).Scan(&day); err != nil {
		t.Fatal(err)
	}

	for name, kw := range map[string]string{"有結果": "死翼騎士", "沒結果": "大不淨者"} {
		out := marketText(t, tl, marketIn{Keywords: []string{kw}, Days: 365})
		if !strings.Contains(out, "FB 社團貼文從 "+day+" 開始收錄") {
			t.Errorf("%s：要寫明實際起日 %s：%s", name, day, out)
		}
		if !strings.Contains(out, "不到要求的 365 天") {
			t.Errorf("%s：要求超過涵蓋範圍要講清楚：%s", name, out)
		}
	}

	out := marketText(t, tl, marketIn{Keywords: []string{"死翼騎士"}, Days: 7})
	if !strings.Contains(out, day) || strings.Contains(out, "不到要求的 7 天") {
		t.Errorf("涵蓋範圍夠時只寫起日，不要警告：%s", out)
	}
}
