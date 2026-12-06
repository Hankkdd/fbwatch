// Package browser 封裝與既有 Chrome 的互動。
//
// collect 與 dumpdom 都走這裡，不要各自實作 —— 兩邊的等待條件曾經分岔，
// 導致其中一支永遠逾時。
package browser

import (
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"

	"github.com/go-rod/rod"
	"github.com/go-rod/rod/lib/launcher"
	"github.com/go-rod/rod/lib/proto"
	"github.com/ysmood/gson"
)

// GroupURL 回傳社團的時間序動態網址。
// 少了 sorting_setting，買賣社團會落在演算法排序的商品分頁，第一屏都是舊內容。
func GroupURL(gid string) string {
	return fmt.Sprintf("https://www.facebook.com/groups/%s/?sorting_setting=CHRONOLOGICAL", gid)
}

// CallTimeout 是單一組 CDP 往返的上限。
//
// 沒有這個上限的話，一個不回應的呼叫會把整支程式卡死：2026-11-09 21:03
// 主 goroutine 停在 DOMGetDocument 整整 89 分鐘，進程活著、Chrome 活著、
// CDP 端點還會回應，所以 Docker 不重啟、熔斷器也數不到任何失敗。
//
// 20 秒是「慢得不合理」而不是「慢」：正常的 DOM 快照是毫秒級，
// 最慢的實測也在 2 秒內。設這麼寬只是不想在機器忙的時候誤殺。
const CallTimeout = 20 * time.Second

// OuterHTML 取渲染後的 DOM。
//
// 刻意不用 Runtime.evaluate —— 不注入任何 JS，避開 CDP 最主要的偵測向量。
// 用 BackendNodeID 而非 NodeID：FB 的 DOM 持續變動，NodeID 會在兩次呼叫之間失效，
// 表現為 "Could not find node with given id"。
//
// 兩個呼叫共用一份逾時預算。它們是同一件事的兩半，分開計時沒有意義。
func OuterHTML(page *rod.Page) (string, error) {
	p := page.Timeout(CallTimeout)
	defer p.CancelTimeout()

	doc, err := proto.DOMGetDocument{Depth: gson.Int(-1), Pierce: true}.Call(p)
	if err != nil {
		return "", err
	}
	res, err := proto.DOMGetOuterHTML{BackendNodeID: doc.Root.BackendNodeID}.Call(p)
	if err != nil {
		return "", err
	}
	return res.OuterHTML, nil
}

// ClosePage 關閉分頁，同樣要有上限 —— 關閉也是 CDP 呼叫，一樣會卡住。
func ClosePage(page *rod.Page) {
	if page == nil {
		return
	}
	p := page.Timeout(CallTimeout)
	defer p.CancelTimeout()
	_ = p.Close()
}

// baseSettle 是看到第一個貼文單元後的無條件等待。
// 相鄰的幾則與時間戳記節點都比容器晚出現，立刻截取會少抓。
const baseSettle = 5 * time.Second

// WaitForFeed 等到動態牆渲染出真實貼文單元。
//
// 貼文的判斷依據是 data-virtualized 出現，不是 loading-state 消失 ——
// 虛擬列表底下永遠留著未渲染項目的骨架，等它們全部消失的條件永遠不會成立。
//
// ready 由呼叫端提供，用來表達「資料齊了」。browser 套件不該自己猜：
// 曾經用正則在整份 DOM 找時間字樣，結果命中了選單之類的無關文字而提早收手。
// ready 為 nil，或在 settle 內始終不成立，都照常回傳目前的 DOM，不視為失敗。
func WaitForFeed(page *rod.Page, timeout, settle time.Duration, ready func(string) bool) (string, error) {
	deadline := time.Now().Add(timeout)
	var doc string

	for {
		var err error
		doc, err = OuterHTML(page)
		if err != nil {
			// DOM 變動造成的暫時性失敗，重試即可
			if time.Now().After(deadline) {
				return "", err
			}
			time.Sleep(time.Second)
			continue
		}
		if strings.Contains(doc, "data-virtualized") {
			break
		}
		if time.Now().After(deadline) {
			return doc, fmt.Errorf("等待 feed 渲染逾時（%s 內未出現任何貼文單元）", timeout)
		}
		time.Sleep(time.Second)
	}

	time.Sleep(baseSettle)
	if d, err := OuterHTML(page); err == nil {
		doc = d
	}
	if ready == nil {
		return doc, nil
	}

	extra := time.Now().Add(settle)
	for !ready(doc) && time.Now().Before(extra) {
		time.Sleep(2 * time.Second)
		if d, err := OuterHTML(page); err == nil {
			doc = d
		}
	}
	return doc, nil
}

// 開頁面的入口是 Session.Load 與 Session.LoadPage（session.go）。以前這裡有同名的
// 套件函式，但它們不檢查登入失效，留著就是一條繞過熔斷的路，所以拿掉了。
//
// Session.LoadPage 與 Session.Load 分開，是因為 WaitForFeed 會先等 data-virtualized
//（虛擬列表的標記），那只存在於動態牆；商品詳情頁沒有，會白等到逾時。

// waitForPage 等到 ready 成立。逾時也回傳目前的 DOM。
func waitForPage(page *rod.Page, timeout time.Duration, ready func(string) bool) (string, error) {
	deadline := time.Now().Add(timeout)
	var doc string
	for {
		if d, err := OuterHTML(page); err == nil {
			doc = d
			if ready == nil || ready(doc) {
				return doc, nil
			}
		}
		if time.Now().After(deadline) {
			return doc, fmt.Errorf("等待頁面就緒逾時（%s）", timeout)
		}
		time.Sleep(time.Second)
	}
}

// Connect 連上已在跑的 Chrome，並關掉 rod 預設的裝置模擬。
//
// rod 預設對它開的每個分頁套用 devices.LaptopWithMDPIScreen：UA 改成 Mac 上的
// Chrome 114、Accept-Language 改成 en、清空 Client Hints、視窗縮成 1280×800。
// 2026-12-06 用指紋檢測站實測才發現我們一直帶著它：同一組登入 cookie，
// 程式開的分頁看起來是 Mac Chrome 114，人在 noVNC 操作時是 Linux Chrome 155，
// 而且分頁自己就前後矛盾（UA 說 Mac、navigator.platform 說 Linux、TLS 特徵是 155）。
// FB 對備用帳號的處分寫的正是「無法建立多個連線階段」。
//
// 所有連 CDP 的程式都必須經過這裡，不要直接 rod.New().ControlURL(...)。
func Connect(cdpURL string) *rod.Browser {
	return rod.New().ControlURL(launcher.MustResolveURL(cdpURL)).MustConnect().NoDefaultDevice()
}

// newPage 開一個分頁並導向 url。導向與拉到前景都有上限 ——
// 會卡住的不是只有讀 DOM。
//
// 開分頁（b.Page）刻意不包逾時：那會讓回傳的 page 繼承一個 20 秒就到期的
// context，後面 WaitForFeed 最長要等 60 秒，會被自己的保護砍掉。
// 要正確處理得把 page 的 context 重新綁回母 context，語意微妙又難驗證 ——
// 綁錯的話一般輪詢（約 10 秒）看不出來，只有 60 秒的內文補抓會壞。
// 開分頁卡住的風險交給看門狗，那一層本來就是為了擋這種沒想到的卡點。
func newPage(b *rod.Browser, url string) (*rod.Page, error) {
	page, err := b.Page(proto.TargetCreateTarget{URL: "about:blank"})
	if err != nil {
		return nil, err
	}
	p := page.Timeout(CallTimeout)
	defer p.CancelTimeout()

	if _, err := (proto.PageNavigate{URL: url}).Call(p); err != nil {
		ClosePage(page)
		return nil, err
	}
	// 背景分頁 Chrome 不渲染，FB 的 feed 會永遠停在骨架狀態
	_ = (proto.PageBringToFront{}).Call(p)
	return page, nil
}

// ErrSessionInvalid 表示登入態失效或帳號被 checkpoint。
//
// 這類失敗絕不能重試：重試會把軟性封鎖升級成硬封鎖，
// 而且恢復需要人工重新登入，機器再試幾次都沒有意義。
var ErrSessionInvalid = errors.New("登入態失效")

// reLoginForm 只認真正的密碼欄標籤。貼文內文出現同樣的字不會誤判：
// 文字節點裡的 < 在 outerHTML 會被跳脫成 &lt;，湊不出 `<input`。
var reLoginForm = regexp.MustCompile(`<input\b[^>]*\btype="password"`)

// LoginWall 判斷頁面是不是蓋著登入框。
//
// 只看網址（LoggedOut）不夠：2026-11-28 帳號驗證完被登出，私密社團沒有轉址，
// 停在原本的社團網址、上面蓋一層登入框。feed 等不到，當成普通逾時；
// 公開社團沒登入也讀得到，每輪的成功把熔斷計數歸零，於是登出狀態下空轉了 10 小時，
// 只收到一則「很久沒有新項目」。
//
// 登入中的頁面不會有密碼欄：9/20 存下的七份登入態 DOM 一個都沒有，
// 登出的社團頁有兩個（頂端列與彈出框）。
func LoginWall(doc string) bool {
	return reLoginForm.MatchString(doc)
}

// LoggedOut 判斷是否被導向登入或 checkpoint。
func LoggedOut(page *rod.Page) (bool, string) {
	p := page.Timeout(CallTimeout)
	defer p.CancelTimeout()
	info, err := p.Info()
	if err != nil {
		return false, ""
	}
	if strings.Contains(info.URL, "/login") || strings.Contains(info.URL, "/checkpoint") {
		return true, info.URL
	}
	return false, info.URL
}
