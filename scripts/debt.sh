#!/bin/sh
# 印出技術債，一行一個；哪些可以接受由 cta.yaml 的 baseline 決定。門檻在 .golangci.yml。
# 成功時 stdout 和 stderr 的每一行都會被當成問題，所以工具的雜訊只在失敗時印。
set -eu
errors=$(mktemp)
trap 'rm -f "$errors"' EXIT
quiet() {
  "$@" 2>"$errors" || { code=$?; cat "$errors" >&2; exit "$code"; }
}
gofiles() {
  find . \( -name vendor -o -name testdata -o -name node_modules -o -name '.?*' \) -prune \
    -o -type f -name '*.go' ! -name '*_test.go' "$@"
}

# 沒有 Go 檔時 golangci-lint 會當成錯誤
if [ -f go.mod ] && [ -n "$(gofiles -print)" ]; then
  quiet "$(go env GOPATH)/bin/golangci-lint" run --tests=false \
    --enable-only dupl,gocyclo,funlen --issues-exit-code=0 \
    --max-issues-per-linter=0 --max-same-issues=0 \
    --output.text.print-issued-lines=false --output.text.colors=false --show-stats=false
fi

gofiles -exec awk '
  FNR==1 {report(); file=substr(FILENAME, 3)}
  {n=FNR}
  END {report()}
  function report() {if (n>300) printf "%s: 檔案有 %d 行 (> 300)\n", file, n; n=0}' {} +

# 只列直接依賴。讀檔案，不用 go list：依賴多的專案它要上網查才列得完
if [ -f go.mod ]; then
  awk '
    /^require \(/ {block=1; next}
    /^\)/ {block=0}
    !block && !/^require / {next}
    {sub(/^require /, "")}
    NF && $1 !~ /^\/\// && !/\/\/ indirect/ {print "module", $1}' go.mod
fi
