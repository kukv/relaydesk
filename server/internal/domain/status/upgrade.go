package status

import (
	"fmt"
	"slices"
	"strings"

	"github.com/kukv/relaydesk/server/internal/domain/color"
)

// legacyDefault は分類を増やす前の既定のステータスのうち、英語名と新しい色に書き換えるもの。
type legacyDefault struct {
	cat                Category
	oldName, newName   string
	oldColor, newColor string
}

var legacyDefaults = []legacyDefault{
	{CategoryInProgress, "実装中", "In Progress", "#2563eb", "#ca8a04"},
	{CategoryInReview, "レビュー待ち", "In Review", "#d97706", "#16a34a"},
	{CategoryDone, "完了", "Done", "#16a34a", "#2563eb"},
}

// UpgradeCategories は分類に backlog と on_hold が無かった頃のワークスペースのステータスを、今の体系にしたコピーを返す。
// 起動時に 1 回だけ流すデータ移行の専用で、利用者の操作ではないので権限は見ない(利用者の操作からは呼ばない)。
//
//  1. 名前が「Backlog」(大文字小文字を区別しない)の not_started を backlog に移す。not_started が空になるなら移さない。
//  2. backlog が空なら Backlog を、3. on_hold が空なら On Hold を足す。名前が使われていれば「Backlog 2」のように空いている名前にする。
//  4. 元の既定の名前のままのステータスを英語名にする。その名前が既にあれば改名しない。
//  5. 4 の対象(改名しなかったものも含む)のうち、色が元の既定のままのものを新しい既定の色にする。
//  6. 分類の順に安定ソートし、並び順を振り直す。
//
// 既に今の体系のワークスペースを通しても何も変わらない。空の Set はそのまま返す。
func UpgradeCategories(s Set) Set {
	if len(s.Statuses) == 0 {
		return s
	}
	ws := s.Statuses[0].WorkspaceID
	s.Statuses = slices.Clone(s.Statuses)

	for i, st := range s.Statuses {
		if st.Category.IsNotStarted() && strings.EqualFold(st.Name.String(), "Backlog") && s.count(CategoryNotStarted) > 1 {
			s.Statuses[i].Category = CategoryBacklog
		}
	}

	for _, add := range []struct {
		cat         Category
		name, color string
	}{
		{CategoryBacklog, "Backlog", "#94a3b8"},
		{CategoryOnHold, "On Hold", "#9333ea"},
	} {
		if s.count(add.cat) > 0 {
			continue
		}
		c, _ := color.New(add.color)
		s.Statuses = append(s.Statuses, Status{ID: NewID(), WorkspaceID: ws, Name: s.freeName(add.name), Color: c, Category: add.cat})
	}

	for i, st := range s.Statuses {
		for _, d := range legacyDefaults {
			if st.Category != d.cat || st.Name.String() != d.oldName {
				continue
			}
			if n, _ := NewName(d.newName); s.checkName(st.ID, n) == nil {
				s.Statuses[i].Name = n
			}
			if st.Color.String() == d.oldColor {
				s.Statuses[i].Color, _ = color.New(d.newColor)
			}
		}
	}

	slices.SortStableFunc(s.Statuses, func(a, b Status) int {
		return slices.Index(categories, a.Category) - slices.Index(categories, b.Category)
	})
	s.renumber()
	return s
}

// freeName は base が空いていれば base を、使われていれば「base 2」「base 3」…のうち最初に空いている名前を返す。
func (s Set) freeName(base string) Name {
	n, _ := NewName(base)
	for i := 2; s.checkName(ID{}, n) != nil; i++ {
		n, _ = NewName(fmt.Sprintf("%s %d", base, i))
	}
	return n
}
