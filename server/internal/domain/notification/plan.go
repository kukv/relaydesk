package notification

import (
	"bytes"
	"slices"

	"github.com/kukv/relaydesk/server/internal/domain/activity"
	"github.com/kukv/relaydesk/server/internal/domain/user"
)

// Reason は通知する理由。To がその理由の宛先。
type Reason struct {
	Kind Kind
	To   user.ID
}

// Plan は 1 つの出来事の理由から、実際に通知する宛先を決める。
// 行為者本人(行為者が人かエージェントのときだけ。ルールの変更は本人にも届く。本人宛ての mentioned は残す)と canReceive が false の人は除き、宛先ごとに優先度の最も高い理由 1 件にまとめて、宛先の ID 順に返す。
// 該当が無いときは空のスライスを返す(nil は返さない)。
func Plan(by activity.Actor, reasons []Reason, canReceive func(user.ID) bool) []Reason {
	best := make(map[user.ID]Reason, len(reasons))
	for _, r := range reasons {
		self := (by.Kind.IsUser() || by.Kind.IsAgent()) && r.To.Principal() == by.Principal
		if (self && !r.Kind.IsMentioned()) || !canReceive(r.To) {
			continue
		}
		if cur, ok := best[r.To]; !ok || r.Kind.priority() > cur.Kind.priority() {
			best[r.To] = r
		}
	}
	out := make([]Reason, 0, len(best))
	for _, r := range best {
		out = append(out, r)
	}
	slices.SortFunc(out, func(a, b Reason) int {
		return bytes.Compare(a.To[:], b.To[:])
	})
	return out
}
