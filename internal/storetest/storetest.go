// Package storetest 給 internal/store 以外的套件跑真的 Postgres 測試用。
package storetest

import (
	"context"
	"fmt"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"fbwatch/internal/store"
)

// New 開一個專屬這個測試、已套好 migration 的資料庫，測試結束就刪掉。
//
// 不能直接用 FBWATCH_TEST_DSN 指的那個庫：`go test ./...` 會同時跑不同套件，
// 而 internal/store 的測試會清空整張 listings，兩邊會互相刪資料。
// 未設 FBWATCH_TEST_DSN 就跳過；名稱不是 _test 結尾就拒絕，理由見 store_test.go。
func New(t *testing.T) (*store.Store, *pgxpool.Pool) {
	t.Helper()
	dsn := os.Getenv("FBWATCH_TEST_DSN")
	if dsn == "" {
		t.Skip("未設 FBWATCH_TEST_DSN，跳過資料庫測試")
	}
	u, err := url.Parse(dsn)
	if err != nil || !strings.HasPrefix(u.Scheme, "postgres") {
		t.Fatal("FBWATCH_TEST_DSN 要用 postgres:// 網址的格式")
	}
	if !strings.HasSuffix(u.Path, "_test") {
		t.Fatalf("拒絕在 %q 上跑測試：資料庫名稱必須以 _test 結尾", strings.TrimPrefix(u.Path, "/"))
	}

	ctx := context.Background()
	admin, err := pgx.Connect(ctx, dsn)
	if err != nil {
		t.Fatalf("連線失敗: %v", err)
	}
	name := fmt.Sprintf("fbwatch_%d_test", time.Now().UnixNano())
	if _, err := admin.Exec(ctx, "CREATE DATABASE "+name); err != nil {
		t.Fatalf("建立測試資料庫失敗: %v", err)
	}
	t.Cleanup(func() {
		if _, err := admin.Exec(ctx, "DROP DATABASE IF EXISTS "+name+" WITH (FORCE)"); err != nil {
			t.Errorf("刪除測試資料庫 %s 失敗: %v", name, err)
		}
		_ = admin.Close(ctx)
	})

	u.Path = "/" + name
	st, err := store.Open(ctx, u.String())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(st.Close)

	// migration 會建立整個 cluster 共用的角色，而 Migrate 自己的鎖只管同一個資料庫。
	// 在共用的庫上拿同一把鎖，才不會跟 internal/store 的測試同時建角色。
	if _, err := admin.Exec(ctx, "SELECT pg_advisory_lock($1)", store.MigrateLockKey); err != nil {
		t.Fatal(err)
	}
	err = st.Migrate(ctx)
	if _, e := admin.Exec(ctx, "SELECT pg_advisory_unlock($1)", store.MigrateLockKey); e != nil {
		t.Fatal(e)
	}
	if err != nil {
		t.Fatalf("migrate 失敗: %v", err)
	}

	pool, err := pgxpool.New(ctx, u.String())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	return st, pool
}
