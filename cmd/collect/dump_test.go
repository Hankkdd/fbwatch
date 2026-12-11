package main

import (
	"bytes"
	"log"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestDumpDetailKeepsNewest(t *testing.T) {
	dir := t.TempDir()
	base := time.Now().Add(-time.Hour)
	for i, id := range []string{"1", "2", "3"} {
		dumpDetail(dir, id, "<html>"+id+"</html>")
		if err := os.Chtimes(filepath.Join(dir, id+".html"), base, base.Add(time.Duration(i)*time.Minute)); err != nil {
			t.Fatalf("set dump timestamp: %v", err)
		}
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

func TestPruneDumpsLogsRemovalFailureAndContinues(t *testing.T) {
	dir := t.TempDir()
	blocked := filepath.Join(dir, "blocked.html")
	if err := os.Mkdir(blocked, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(blocked, "child"), []byte("fixture"), 0o600); err != nil {
		t.Fatal(err)
	}
	removable := filepath.Join(dir, "removable.html")
	if err := os.WriteFile(removable, []byte("fixture"), 0o600); err != nil {
		t.Fatal(err)
	}
	older := time.Now().Add(-time.Hour)
	if err := os.Chtimes(removable, older, older); err != nil {
		t.Fatalf("set dump timestamp: %v", err)
	}
	var output bytes.Buffer
	previous := log.Writer()
	log.SetOutput(&output)
	t.Cleanup(func() { log.SetOutput(previous) })

	pruneDumps(dir, 0)
	if !strings.Contains(output.String(), "Failed to remove detail dump "+blocked) {
		t.Fatalf("missing removal failure log: %s", output.String())
	}
	if _, err := os.Stat(removable); !os.IsNotExist(err) {
		t.Fatalf("removable dump was not removed: %v", err)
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
