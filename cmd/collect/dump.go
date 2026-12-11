package main

import (
	"errors"
	"log"
	"os"
	"path/filepath"
	"regexp"
	"sort"
)

// detailDumpDir 設了就把每則補抓的詳情頁存下來，給解析器當測試資料用。
// 這些頁是 collector 本來就要開的，存檔不會多打 FB 一次。
var detailDumpDir = os.Getenv("FBWATCH_DETAIL_DUMP_DIR")

// keepDumps 是最多留幾份。一頁一兩 MB，只是要拿樣本，不需要一直累積。
const keepDumps = 20

var safeID = regexp.MustCompile(`^[0-9A-Za-z_-]+$`)

// dumpDetail 存一份詳情頁，並把最舊的刪到剩 keepDumps 份。失敗只記 log，不影響補抓。
func dumpDetail(dir, id, doc string) {
	if dir == "" || !safeID.MatchString(id) {
		return
	}
	if err := os.WriteFile(filepath.Join(dir, id+".html"), []byte(doc), 0o600); err != nil {
		log.Printf("存詳情頁 %s 失敗: %v", id, err)
		return
	}
	pruneDumps(dir, keepDumps)
}

func pruneDumps(dir string, keep int) {
	files, err := filepath.Glob(filepath.Join(dir, "*.html"))
	if err != nil || len(files) <= keep {
		return
	}
	mtime := map[string]int64{}
	for _, f := range files {
		if st, err := os.Stat(f); err == nil {
			mtime[f] = st.ModTime().UnixNano()
		}
	}
	sort.Slice(files, func(i, j int) bool { return mtime[files[i]] > mtime[files[j]] })
	for _, f := range files[keep:] {
		if err := os.Remove(f); err != nil && !errors.Is(err, os.ErrNotExist) {
			log.Printf("Failed to remove detail dump %s: %v", f, err)
		}
	}
}
