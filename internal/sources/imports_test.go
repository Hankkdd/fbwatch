// Package sources_test 檢查來源之間的依賴方向。規則看路徑判斷，新增來源不必改這裡。
package sources_test

import (
	"go/parser"
	"go/token"
	"io/fs"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

const sourcesDir = "internal/sources"

// sourceOf 回傳路徑屬於哪個來源；inside 是它在不在 internal/sources 底下。
func sourceOf(dir string) (name string, inside bool) {
	if dir == sourcesDir {
		return "", true
	}
	rest, ok := strings.CutPrefix(dir, sourcesDir+"/")
	name, _, _ = strings.Cut(rest, "/")
	return name, ok
}

// within 說明 dir 是不是 root 或在它底下。
func within(dir, root string) bool {
	return dir == root || strings.HasPrefix(dir, root+"/")
}

// violation 說明 dir 裡的程式為什麼不能引用 imported，可以的話回傳空字串。
// 兩個參數都是相對於 repo 根目錄的路徑。
func violation(dir, imported string) string {
	if (within(dir, "internal/watch") || within(dir, sourcesDir)) && within(imported, "internal/notify") {
		return "核心與來源不能引用通知管道"
	}
	target, ok := sourceOf(imported)
	if !ok {
		return ""
	}
	from, inside := sourceOf(dir)
	switch {
	case inside && from != target:
		return "來源之間不能互相引用；共用的東西放到 internal 底下其他套件"
	case !inside && strings.HasPrefix(dir, "internal/"):
		// 不只 watch、store、notify：它們會用到的其他共用套件也不行，否則會間接引用到來源。
		return "共用套件不能引用來源；來源的程式放在自己的資料夾，由 cmd 組裝"
	}
	return ""
}

func TestImportsKeepSourcesIndependent(t *testing.T) {
	const root = "../.."
	checked := map[string]bool{}
	err := filepath.WalkDir(filepath.Join(root, "internal"), func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() || !strings.HasSuffix(path, ".go") {
			return nil
		}
		file, err := parser.ParseFile(token.NewFileSet(), path, nil, parser.ImportsOnly)
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		dir := filepath.ToSlash(filepath.Dir(rel))
		checked[dir] = true
		for _, spec := range file.Imports {
			imported, err := strconv.Unquote(spec.Path.Value)
			if err != nil {
				return err
			}
			if why := violation(dir, strings.TrimPrefix(imported, "fbwatch/")); why != "" {
				t.Errorf("%s 引用了 %s：%s", rel, imported, why)
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	// 走錯目錄時什麼都不會檢查到，不能當成通過。
	for _, dir := range []string{"internal/watch", "internal/store", "internal/notify"} {
		if !checked[dir] {
			t.Errorf("沒有檢查到 %s", dir)
		}
	}
}

func TestViolation(t *testing.T) {
	for _, c := range []struct {
		dir, imported string
		bad           bool
	}{
		{"internal/watch", "internal/notify", true},
		{"internal/watch/watchtest", "internal/notify/discord", true},
		{"internal/sources/a", "internal/notify", true},
		{"internal/sources/a/sub", "internal/notify/discord", true},
		{"internal/watch", "internal/sources/a", true},
		{"internal/watch/watchtest", "internal/sources/a", true},
		{"internal/store", "internal/sources/a/sub", true},
		{"internal/notify", "internal/sources/a", true},
		{"internal/keyword", "internal/sources/a", true},
		{"internal/sources/a", "internal/sources/b", true},
		{"internal/sources/a", "internal/sources/ab", true},
		{"internal/sources/a", "internal/sources", true},
		{"internal/sources", "internal/sources/a", true},
		{"internal/sources/a/sub", "internal/sources/a", false},
		{"internal/sources/a", "internal/watch", false},
		{"cmd/shops", "internal/sources/a", false},
	} {
		if got := violation(c.dir, c.imported) != ""; got != c.bad {
			t.Errorf("%s 引用 %s：違規 = %v，預期 %v", c.dir, c.imported, got, c.bad)
		}
	}
}
