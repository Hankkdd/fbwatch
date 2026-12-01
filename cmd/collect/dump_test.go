package main

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestDumpDetailKeepsNewest(t *testing.T) {
	dir := t.TempDir()
	base := time.Now().Add(-time.Hour)
	for i, id := range []string{"1", "2", "3"} {
		dumpDetail(dir, id, "<html>"+id+"</html>")
		os.Chtimes(filepath.Join(dir, id+".html"), base, base.Add(time.Duration(i)*time.Minute))
	}
	pruneDumps(dir, 2)
	files, _ := filepath.Glob(filepath.Join(dir, "*.html"))
	if len(files) != 2 {
		t.Fatalf("要剩 2 份: %v", files)
	}
	if _, err := os.Stat(filepath.Join(dir, "1.html")); !os.IsNotExist(err) {
		t.Error("最舊的那份要被刪掉")
	}
}

func TestDumpDetailRejectsOddIDs(t *testing.T) {
	dir := t.TempDir()
	dumpDetail(dir, "../escape", "x")
	dumpDetail("", "1", "x")
	if files, _ := filepath.Glob(filepath.Join(dir, "*")); len(files) != 0 {
		t.Errorf("不該寫出檔案: %v", files)
	}
}
