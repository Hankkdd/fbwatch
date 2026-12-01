package schedule

import (
	"testing"
	"time"
)

func TestNightWindowWrapsMidnight(t *testing.T) {
	c := Default() // 02:00–06:00 為夜間
	cases := []struct {
		hour  int
		night bool
	}{
		// 01 點貼文量跟下午同級，必須留在日間的快節奏裡
		{0, false}, {1, false},
		{2, true}, {3, true}, {5, true},
		{6, false}, {12, false}, {23, false},
	}
	for _, tc := range cases {
		if got := c.isNight(tc.hour); got != tc.night {
			t.Errorf("%02d 時 isNight = %v, want %v", tc.hour, got, tc.night)
		}
	}
}

func TestNextStaysInRange(t *testing.T) {
	c := Default()
	day := time.Date(2026, 9, 20, 14, 0, 0, 0, time.Local)
	night := time.Date(2026, 9, 20, 3, 0, 0, 0, time.Local)

	for i := 0; i < 200; i++ {
		d := c.Next(day)
		if d < c.DayMin || d >= c.DayMax {
			t.Fatalf("日間間隔 %s 超出 [%s, %s)", d, c.DayMin, c.DayMax)
		}
		n := c.Next(night)
		if n < c.NightMin || n >= c.NightMax {
			t.Fatalf("夜間間隔 %s 超出 [%s, %s)", n, c.NightMin, c.NightMax)
		}
	}
}

// 固定間隔是機器人簽章，抖動必須真的有變化
func TestNextIsJittered(t *testing.T) {
	c := Default()
	at := time.Date(2026, 9, 20, 14, 0, 0, 0, time.Local)
	seen := map[time.Duration]bool{}
	for i := 0; i < 50; i++ {
		seen[c.Next(at)] = true
	}
	if len(seen) < 10 {
		t.Fatalf("50 次只產生 %d 種間隔，抖動不足", len(seen))
	}
}

func TestFromEnvOverrides(t *testing.T) {
	env := map[string]string{
		"FBWATCH_POLL_DAY_MIN":   "45",
		"FBWATCH_POLL_DAY_MAX":   "120",
		"FBWATCH_POLL_NIGHT_MIN": "300",
	}
	c := FromEnv(func(k string) string { return env[k] })

	if c.DayMin != 45*time.Second || c.DayMax != 120*time.Second {
		t.Errorf("日間 = %s–%s, want 45s–120s", c.DayMin, c.DayMax)
	}
	if c.NightMin != 300*time.Second {
		t.Errorf("夜間下限 = %s, want 300s", c.NightMin)
	}
	if c.NightMax != Default().NightMax {
		t.Errorf("未設定的項目應保持預設，實得 %s", c.NightMax)
	}
}

// 間隔太短會讓隨機化失去意義，變成穩定的高頻打點 —— 那正是機器人簽章。
func TestFromEnvEnforcesFloor(t *testing.T) {
	env := map[string]string{"FBWATCH_POLL_DAY_MIN": "2", "FBWATCH_POLL_DAY_MAX": "3"}
	c := FromEnv(func(k string) string { return env[k] })
	if c.DayMin < 30*time.Second {
		t.Errorf("DayMin = %s，應被下限保護在 30s 以上", c.DayMin)
	}
	if c.DayMax <= c.DayMin {
		t.Errorf("DayMax(%s) 必須大於 DayMin(%s)", c.DayMax, c.DayMin)
	}
}

func TestFromEnvIgnoresGarbage(t *testing.T) {
	env := map[string]string{"FBWATCH_POLL_DAY_MIN": "abc", "FBWATCH_POLL_DAY_MAX": "-5"}
	c := FromEnv(func(k string) string { return env[k] })
	if c.DayMin != Default().DayMin || c.DayMax != Default().DayMax {
		t.Errorf("無效值應退回預設，實得 %s–%s", c.DayMin, c.DayMax)
	}
}

// 夜間視窗的邊界會隨社團的作息改變，應該能調而不必改程式
func TestNightWindowFromEnv(t *testing.T) {
	c := FromEnv(func(k string) string {
		return map[string]string{"FBWATCH_NIGHT_START": "3", "FBWATCH_NIGHT_END": "7"}[k]
	})
	if c.NightStart != 3 || c.NightEnd != 7 {
		t.Fatalf("夜間視窗 = %d–%d, want 3–7", c.NightStart, c.NightEnd)
	}
	if c.isNight(2) || !c.isNight(3) || !c.isNight(6) || c.isNight(7) {
		t.Error("邊界判定不對")
	}
}

func TestNightWindowRejectsBadHours(t *testing.T) {
	for _, bad := range []string{"24", "-1", "abc"} {
		c := FromEnv(func(k string) string {
			if k == "FBWATCH_NIGHT_START" {
				return bad
			}
			return ""
		})
		if c.NightStart != Default().NightStart {
			t.Errorf("%q 應被忽略，實得 %d", bad, c.NightStart)
		}
	}
}

// 起點等於終點會讓跨午夜那條分支永遠為真，整天都變成夜間 —— 等於監控停擺
func TestNightWindowRejectsEmptyRange(t *testing.T) {
	c := FromEnv(func(k string) string {
		return map[string]string{"FBWATCH_NIGHT_START": "4", "FBWATCH_NIGHT_END": "4"}[k]
	})
	if c.isNight(12) {
		t.Error("中午不該被判成夜間")
	}
}

func paused(start, end int) Config {
	c := Default()
	c.NightStart, c.NightEnd, c.NightPause = start, end, true
	return c
}

// 醒來落在夜間就睡到夜間結束，結束後再隨機多等一點。
func TestNightPauseSleepsUntilMorning(t *testing.T) {
	c := paused(1, 8)
	cases := map[string]time.Time{
		"日間最後一輪醒來會落在夜間": time.Date(2026, 12, 1, 0, 59, 0, 0, time.Local),
		"夜間啟動": time.Date(2026, 12, 1, 3, 30, 0, 0, time.Local),
	}
	morning := time.Date(2026, 12, 1, 8, 0, 0, 0, time.Local)
	for name, now := range cases {
		for i := 0; i < 100; i++ {
			wake := now.Add(c.Next(now))
			if wake.Before(morning) || !wake.Before(morning.Add(pauseJitter)) {
				t.Fatalf("%s: 醒來在 %s，want [08:00, 08:15)", name, wake.Format("15:04:05"))
			}
		}
	}
}

func TestNightPauseWrapsMidnight(t *testing.T) {
	c := paused(23, 7)
	now := time.Date(2026, 12, 1, 23, 10, 0, 0, time.Local)
	wake := now.Add(c.Next(now))
	morning := time.Date(2026, 12, 2, 7, 0, 0, 0, time.Local)
	if wake.Before(morning) || !wake.Before(morning.Add(pauseJitter)) {
		t.Fatalf("醒來在 %s，want 隔天 07:00 之後 15 分鐘內", wake.Format("01-02 15:04"))
	}
}

// 白天照常，不能因為開了暫停就變慢。
func TestNightPauseLeavesDaytimeAlone(t *testing.T) {
	c := paused(1, 8)
	now := time.Date(2026, 12, 1, 14, 0, 0, 0, time.Local)
	for i := 0; i < 100; i++ {
		if d := c.Next(now); d < c.DayMin || d >= c.DayMax {
			t.Fatalf("日間間隔 %s 超出 [%s, %s)", d, c.DayMin, c.DayMax)
		}
	}
}

func TestNightPauseFromEnv(t *testing.T) {
	on := FromEnv(func(k string) string { return map[string]string{"FBWATCH_NIGHT_PAUSE": "1"}[k] })
	off := FromEnv(func(string) string { return "" })
	if !on.NightPause || off.NightPause {
		t.Fatalf("NightPause on=%v off=%v", on.NightPause, off.NightPause)
	}
}
