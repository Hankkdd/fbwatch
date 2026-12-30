package main

import (
	"bytes"
	"context"
	"fmt"
	"image"
	"image/png"
	"log"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgproto3"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"

	"fbwatch/internal/blob"
)

type fakeResult struct {
	oids []uint32
	row  []string
	cut  bool // 送完一列就斷線，不送結尾
}

// fakePG 是只會照順序回答查詢的假 Postgres。真的資料庫沒辦法穩定地在讀到一半時斷線。
func fakePG(t *testing.T, results ...fakeResult) *pgxpool.Pool {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })

	var next atomic.Int32
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go func() {
				defer conn.Close()
				servePG(conn, func() (fakeResult, bool) {
					i := int(next.Add(1)) - 1
					if i >= len(results) {
						return fakeResult{}, false
					}
					return results[i], true
				})
			}()
		}
	}()

	cfg, err := pgxpool.ParseConfig("postgres://fake@" + ln.Addr().String() + "/fake?sslmode=disable")
	if err != nil {
		t.Fatal(err)
	}
	// 一個查詢只有一來一回，假伺服器不必處理 prepare
	cfg.ConnConfig.DefaultQueryExecMode = pgx.QueryExecModeSimpleProtocol
	pool, err := pgxpool.NewWithConfig(context.Background(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	return pool
}

func servePG(conn net.Conn, nextResult func() (fakeResult, bool)) {
	be := pgproto3.NewBackend(conn, conn)
	if _, err := be.ReceiveStartupMessage(); err != nil {
		return
	}
	be.Send(&pgproto3.AuthenticationOk{})
	be.Send(&pgproto3.ParameterStatus{Name: "standard_conforming_strings", Value: "on"})
	be.Send(&pgproto3.ParameterStatus{Name: "client_encoding", Value: "UTF8"})
	be.Send(&pgproto3.ReadyForQuery{TxStatus: 'I'})
	if be.Flush() != nil {
		return
	}
	for {
		msg, err := be.Receive()
		if err != nil {
			return
		}
		if _, ok := msg.(*pgproto3.Query); !ok {
			return
		}
		res, ok := nextResult()
		if !ok {
			return
		}
		desc, row := &pgproto3.RowDescription{}, &pgproto3.DataRow{}
		for i, oid := range res.oids {
			desc.Fields = append(desc.Fields, pgproto3.FieldDescription{Name: []byte("c"), DataTypeOID: oid, DataTypeSize: -1, TypeModifier: -1})
			row.Values = append(row.Values, []byte(res.row[i]))
		}
		be.Send(desc)
		be.Send(row)
		if !res.cut {
			be.Send(&pgproto3.CommandComplete{CommandTag: []byte("SELECT 1")})
			be.Send(&pgproto3.ReadyForQuery{TxStatus: 'I'})
		}
		if be.Flush() != nil || res.cut {
			return
		}
	}
}

func TestMarketReportsConnectionLostMidRead(t *testing.T) {
	posts := fakeResult{
		oids: []uint32{pgtype.TimestamptzOID, pgtype.TextOID, pgtype.TextOID, pgtype.TextOID, pgtype.TextOID, pgtype.Int4OID},
		row:  []string{"2026-01-02 03:04:05+00", "死翼騎士", "全新", "selling", "https://example.com/1", "1500"},
	}
	items := fakeResult{
		oids: []uint32{pgtype.TextOID, pgtype.TextOID, pgtype.Int4OID, pgtype.TextOID, pgtype.TimestamptzOID},
		row:  []string{"測試賣場", "死翼騎士", "1600", "", "2026-01-02 03:04:05+00"},
	}
	cov := fakeResult{
		oids: []uint32{pgtype.TimestamptzOID, pgtype.TimestamptzOID},
		row:  []string{"2026-01-02 03:04:05+00", "2026-01-02 03:04:05+00"},
	}
	cut := func(r fakeResult) fakeResult { r.cut = true; return r }

	for _, c := range []struct {
		name    string
		results []fakeResult
		wantErr bool
	}{
		{"完整讀完", []fakeResult{posts, items, cov}, false},
		{"貼文讀到一半斷線", []fakeResult{cut(posts), items}, true},
		{"賣場讀到一半斷線", []fakeResult{posts, cut(items)}, true},
	} {
		t.Run(c.name, func(t *testing.T) {
			tl := &tools{db: fakePG(t, c.results...)}
			_, _, err := tl.market(context.Background(), nil, marketIn{Keywords: []string{"死翼騎士"}})
			if (err != nil) != c.wantErr {
				t.Fatalf("err = %v，wantErr = %v", err, c.wantErr)
			}
		})
	}
}

// 照片清單讀到一半斷線時不讓整個查詢失敗：已讀到的照片照給，但要留下紀錄。
func TestListingImagesLogsConnectionLostMidRead(t *testing.T) {
	var photo bytes.Buffer
	if err := png.Encode(&photo, image.NewRGBA(image.Rect(0, 0, 8, 8))); err != nil {
		t.Fatal(err)
	}
	s3 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Has("location") {
			fmt.Fprint(w, `<LocationConstraint xmlns="http://s3.amazonaws.com/doc/2006-03-01/"></LocationConstraint>`)
			return
		}
		w.Header().Set("ETag", `"x"`)
		http.ServeContent(w, r, "", time.Unix(1, 0), bytes.NewReader(photo.Bytes()))
	}))
	defer s3.Close()
	images, err := blob.Open(context.Background(), strings.TrimPrefix(s3.URL, "http://"), "u", "p", "photos")
	if err != nil {
		t.Fatal(err)
	}

	var logged bytes.Buffer
	log.SetOutput(&logged)
	defer log.SetOutput(os.Stderr)

	tl := &tools{
		db:     fakePG(t, fakeResult{oids: []uint32{pgtype.TextOID}, row: []string{"a.png"}, cut: true}),
		images: images,
	}
	if got := tl.listingImages(context.Background(), "123", 4); len(got) != 1 {
		t.Errorf("拿到 %d 張照片，預期保留已讀到的 1 張；log：%s", len(got), logged.String())
	}
	if !strings.Contains(logged.String(), "listing 123: 照片清單沒讀完") {
		t.Errorf("斷線沒有留下紀錄，log：%q", logged.String())
	}
}
