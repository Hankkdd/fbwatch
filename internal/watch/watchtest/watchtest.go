// Package watchtest 是每個來源都要通過的共用測試。
package watchtest

import (
	"context"
	"reflect"
	"testing"

	"fbwatch/internal/watch"
)

// Run 檢查來源有沒有守住 watch.Source 對待通知內容的約定。
// 呼叫前要先讓 src 有至少兩則待通知的內容。
func Run(t *testing.T, src watch.Source) {
	t.Helper()
	ctx := context.Background()
	pending := func(limit int) []watch.Notification {
		t.Helper()
		ns, err := src.Pending(ctx, limit)
		if err != nil {
			t.Fatal(err)
		}
		return ns
	}
	mark := func(ids ...int64) {
		t.Helper()
		if err := src.MarkNotified(ctx, ids); err != nil {
			t.Fatal(err)
		}
	}

	const limit = 100
	all := pending(limit)
	if len(all) < 2 {
		t.Fatalf("至少要準備兩則待通知，實得 %d 則", len(all))
	}
	seen := map[int64]bool{}
	for _, n := range all {
		if seen[n.ID] {
			t.Errorf("識別碼 %d 重複", n.ID)
		}
		seen[n.ID] = true
		if n.Text == "" {
			t.Errorf("識別碼 %d 沒有文字，手機推播會是空的", n.ID)
		}
	}
	if got := pending(1); !reflect.DeepEqual(got, all[:1]) {
		t.Errorf("limit 為 1 時該只回第一則，實得 %+v", got)
	}

	if got := pending(limit); !reflect.DeepEqual(got, all) {
		t.Errorf("沒標記的下次該原樣還在\n原本 %+v\n實得 %+v", all, got)
	}

	mark(all[0].ID)
	if got := pending(limit); !reflect.DeepEqual(got, all[1:]) {
		t.Errorf("標記後該只少那一則\n預期 %+v\n實得 %+v", all[1:], got)
	}

	mark(all[0].ID)
	if got := pending(limit); !reflect.DeepEqual(got, all[1:]) {
		t.Errorf("重複標記不該影響其他通知\n預期 %+v\n實得 %+v", all[1:], got)
	}

	for _, n := range all {
		mark(n.ID)
	}
	if got := pending(limit); len(got) != 0 {
		t.Errorf("全部標記後不該還有待通知，實得 %+v", got)
	}
}
