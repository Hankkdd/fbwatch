package shopwatch

import (
	"errors"
	"fmt"
	"strings"
	"testing"

	"fbwatch/internal/myship"
	"fbwatch/internal/store"
)

// 單次失敗很常見（連線抖動、對方重啟），每次都叫會變成雜訊而沒人看；
// 但一直失敗下去也不該安靜 —— 一個賣場連續失敗十天沒人發現就是這樣。
func TestShopFailuresAlertsOnceAtThreshold(t *testing.T) {
	f := NewFailures()
	for i := 1; i < AlertAfter; i++ {
		if f.Fail("A", AlertAfter) {
			t.Fatalf("第 %d 次就告警，太早了", i)
		}
	}
	if !f.Fail("A", AlertAfter) {
		t.Fatalf("第 %d 次應該告警", AlertAfter)
	}
	for i := 0; i < 20; i++ {
		if f.Fail("A", AlertAfter) {
			t.Fatal("同一次故障不該重複告警")
		}
	}
}

// 恢復之後再壞，還是要再叫一次 —— 不然第二次故障會被第一次的旗標蓋掉
func TestShopFailuresResetsAfterSuccess(t *testing.T) {
	f := NewFailures()
	for i := 0; i < AlertAfter; i++ {
		f.Fail("A", AlertAfter)
	}
	f.OK("A")
	for i := 1; i < AlertAfter; i++ {
		if f.Fail("A", AlertAfter) {
			t.Fatalf("歸零後第 %d 次就告警，太早了", i)
		}
	}
	if !f.Fail("A", AlertAfter) {
		t.Error("恢復之後再壞應該再告警一次")
	}
}

// 各賣場各算各的，一個壞掉不該影響另一個的計數
func TestShopFailuresAreIndependent(t *testing.T) {
	f := NewFailures()
	for i := 0; i < AlertAfter; i++ {
		f.Fail("A", AlertAfter)
	}
	if f.Fail("B", AlertAfter) {
		t.Error("B 才失敗一次，不該告警")
	}
}

// 站台沒反應跟版型壞了的處置相反：前者等就好，後者要改程式。
// 標題指錯方向的話，每則告警都得讀第二行才知道該不該理。
func TestShopAlertSeparatesSiteOutageFromLayoutChange(t *testing.T) {
	site := fmt.Errorf("%w: HTTP 503", myship.ErrSiteUnavailable)
	after, headline := AlertFor(site)
	if after != AlertAfterSite {
		t.Errorf("站台類該用寬鬆門檻 %d，實得 %d", AlertAfterSite, after)
	}
	if strings.Contains(headline, "版型") {
		t.Errorf("站台沒反應不該說版型變了: %q", headline)
	}

	layout := errors.New("頁面解析不出任何商品（12345 位元組），版型可能已變更")
	after, headline = AlertFor(layout)
	if after != AlertAfter {
		t.Errorf("版型類該用嚴格門檻 %d，實得 %d", AlertAfter, after)
	}
	if !strings.Contains(headline, "版型") {
		t.Errorf("解析不出商品該指向版型: %q", headline)
	}
}

// 站台類的門檻要真的比較寬：10 分鐘的維護不該叫人起來。
func TestSiteOutageStaysQuietBelowItsThreshold(t *testing.T) {
	if AlertAfterSite <= AlertAfter {
		t.Fatalf("站台類門檻 %d 應該比版型類 %d 寬", AlertAfterSite, AlertAfter)
	}
	f := NewFailures()
	for i := 1; i < AlertAfterSite; i++ {
		if f.Fail("A", AlertAfterSite) {
			t.Fatalf("站台類第 %d 次就告警，太早了", i)
		}
	}
	if !f.Fail("A", AlertAfterSite) {
		t.Errorf("第 %d 次應該告警", AlertAfterSite)
	}
}

// 連續失敗中途錯誤類型換了（503 之後變成解析失敗），計數不該歸零 ——
// 歸零的話一直在兩類之間跳動的故障會永遠叫不出來。
func TestShopFailuresKeepCountingAcrossErrorClasses(t *testing.T) {
	f := NewFailures()
	for i := 1; i < AlertAfter; i++ {
		f.Fail("A", AlertAfterSite) // 先當站台類累計，都還不到寬門檻
	}
	if !f.Fail("A", AlertAfter) {
		t.Error("改用嚴格門檻時，先前累計的次數應該算進去")
	}
}

// 截斷跟另外兩類的方向相反：其他失敗是「沒拿到資料」，截斷是「拿到了但主動丟掉」。
// 丟掉期間所有商品變動都被擋住，包含真實的完售與下架，所以門檻要最嚴。
func TestShopAlertTreatsIncompleteFetchAsItsOwnClass(t *testing.T) {
	err := fmt.Errorf("%w：賣場 GMX 這輪只抓到 3 件、原有 20 件", store.ErrIncompleteFetch)
	after, headline := AlertFor(err)
	if after != AlertAfterTrunc {
		t.Errorf("截斷類門檻應為 %d，實得 %d", AlertAfterTrunc, after)
	}
	if strings.Contains(headline, "版型") || strings.Contains(headline, "站台沒反應") {
		t.Errorf("截斷不該被歸成另外兩類: %q", headline)
	}
}

// 三類的門檻關係：截斷最嚴 < 版型 < 站台最寬。
// 順序錯了會讓最該吵的那一類反而最晚講話。
func TestShopAlertThresholdOrdering(t *testing.T) {
	if !(AlertAfterTrunc < AlertAfter && AlertAfter < AlertAfterSite) {
		t.Errorf("門檻順序應為 截斷(%d) < 版型(%d) < 站台(%d)",
			AlertAfterTrunc, AlertAfter, AlertAfterSite)
	}
}

// 截斷要能累積。原本的寫法在抓取成功後就把計數歸零，
// 之後才做同步 —— 截斷永遠到不了門檻，等於這個告警不存在。
func TestIncompleteFetchAccumulatesAcrossCycles(t *testing.T) {
	f := NewFailures()
	for i := 1; i < AlertAfterTrunc; i++ {
		if f.Fail("GMX", AlertAfterTrunc) {
			t.Fatalf("第 %d 輪就告警，太早了", i)
		}
	}
	if !f.Fail("GMX", AlertAfterTrunc) {
		t.Errorf("連續 %d 輪截斷應該告警", AlertAfterTrunc)
	}
}
