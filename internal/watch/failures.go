package watch

// Failures 記住每個對象（例如一個賣場）連續失敗幾次，以及告警過了沒。
// 成功一次就歸零，所以恢復之後再壞還會再叫一次。
type Failures struct {
	n       map[string]int
	alerted map[string]bool
}

func NewFailures() *Failures {
	return &Failures{n: map[string]int{}, alerted: map[string]bool{}}
}

func (f *Failures) OK(id string) {
	delete(f.n, id)
	delete(f.alerted, id)
}

// Fail 累計一次失敗，回傳這次要不要告警（只在跨過門檻那次回 true）。
//
// after 由當下這次的錯誤類型決定，不是固定值。計數本身共用：
// 連續失敗就是連續失敗，中途錯誤類型換了也不該歸零。
func (f *Failures) Fail(id string, after int) bool {
	f.n[id]++
	if f.n[id] >= after && !f.alerted[id] {
		f.alerted[id] = true
		return true
	}
	return false
}
