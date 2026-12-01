package browser

import (
	"errors"
	"fmt"
	"testing"
)

// 熔斷靠 errors.Is 辨識登入態失效。若包裝方式錯了（例如用 %v 而非 %w），
// 熔斷永遠不會觸發，而且是靜默的 —— 系統會一直重試到帳號被硬封鎖。
func TestSessionInvalidSurvivesWrapping(t *testing.T) {
	err := fmt.Errorf("%w：被導向 https://www.facebook.com/checkpoint/", ErrSessionInvalid)
	if !errors.Is(err, ErrSessionInvalid) {
		t.Fatal("包裝後應仍可用 errors.Is 辨識")
	}
}

func TestOtherErrorsAreNotSessionInvalid(t *testing.T) {
	err := fmt.Errorf("等待 feed 渲染逾時（60s）")
	if errors.Is(err, ErrSessionInvalid) {
		t.Fatal("一般逾時不該被當成登入態失效 —— 那會讓偶發問題直接熔斷")
	}
}

func TestGroupURLForcesChronological(t *testing.T) {
	got := GroupURL("100000000000001")
	want := "https://www.facebook.com/groups/100000000000001/?sorting_setting=CHRONOLOGICAL"
	if got != want {
		t.Errorf("GroupURL = %q, want %q（少了排序參數會落在演算法排序的商品分頁）", got, want)
	}
}

func TestLoginWallSeesThePasswordField(t *testing.T) {
	for name, doc := range map[string]string{
		"頂端列":    `<form id="login_form"><input type="email" name="email"><input class="x1" type="password" name="pass"></form>`,
		"屬性順序不同": `<input name="pass" id="_r_5_" type="password" dir="ltr">`,
	} {
		if !LoginWall(doc) {
			t.Errorf("%s: want login wall", name)
		}
	}
}

// 貼文內文是賣家寫的，寫出 type="password" 也不能讓我們熔斷。
func TestLoginWallIgnoresPostText(t *testing.T) {
	for name, doc := range map[string]string{
		"登入中的社團頁": `<div data-virtualized="false"><div role="article">出售 噴筆 1200</div></div>`,
		"內文寫了標籤":  `<div role="article">&lt;input type="password" name="pass"&gt; 這樣寫網頁會被盜</div>`,
		"一般欄位":    `<input type="text" name="q" placeholder="搜尋社團">`,
	} {
		if LoginWall(doc) {
			t.Errorf("%s: want no login wall", name)
		}
	}
}
