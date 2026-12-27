package discord

import (
	"bufio"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"reflect"
	"strings"
	"testing"

	"fbwatch/internal/watch"
)

// 預期值是重構前程式實際送到本機 HTTP 伺服器的請求。
func TestLegacyRequests(t *testing.T) {
	f, err := os.Open("testdata/legacy.jsonl")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	var want []string
	scanner := bufio.NewScanner(f)
	for scanner.Scan() {
		want = append(want, scanner.Text())
	}
	if err := scanner.Err(); err != nil {
		t.Fatal(err)
	}
	var got []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, err := io.ReadAll(r.Body)
		if err != nil {
			t.Error(err)
		}
		got = append(got, string(b))
		w.WriteHeader(http.StatusNoContent)
	}))
	defer srv.Close()
	c := New(srv.URL, "42")
	ns := []watch.Notification{
		{Title: "限量版海報", ShopName: "範例賣場", Summary: "新上架 $1200", Body: "新上架 $1200　剩 1 件", Kind: "new", Available: true, Important: true},
		{Title: "限量版海報", ShopName: "範例賣場", Summary: "$1500 ↓ $1200", Body: "$1500 ↓ $1200　剩 1 件", Kind: "price", Available: true, Important: true},
		{Title: "限量版海報", ShopName: "範例賣場", Summary: "完售", Body: "完售　原價 $1200", Kind: "soldout"},
		{Title: "限量版海報", ShopName: "範例賣場", Summary: "已從賣場消失", Body: "已從賣場消失　原價 $1500", Kind: "removed"},
	}
	for _, n := range ns {
		n.URL = url
		n.ImageURL = img
		if err := c.SendChange(context.Background(), n); err != nil {
			t.Fatal(err)
		}
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("請求與重構前不同\n實得: %q\n預期: %q", got, want)
	}
}

func TestNoSummon(t *testing.T) {
	for _, tc := range []struct {
		name, id string
		summon   bool
	}{{"未設對象", "", true}, {"不需通知", "42", false}} {
		t.Run(tc.name, func(t *testing.T) {
			var got map[string]any
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if err := json.NewDecoder(r.Body).Decode(&got); err != nil {
					t.Error(err)
				}
				w.WriteHeader(http.StatusNoContent)
			}))
			defer srv.Close()
			c := New(srv.URL, tc.id)
			if err := c.SendChange(context.Background(), watch.Notification{Title: "內容", ShopName: "賣場", Summary: "變動", Important: tc.summon}); err != nil {
				t.Fatal(err)
			}
			mentions := got["allowed_mentions"].(map[string]any)
			if _, ok := mentions["users"]; ok {
				t.Errorf("不應通知對象: %v", got)
			}
			if strings.Contains(got["content"].(string), "<@") {
				t.Errorf("不應加入召喚: %v", got)
			}
		})
	}
}
