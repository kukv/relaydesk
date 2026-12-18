// Package mention は本文の <@kind:UUID> のメンションを読む。タスクの本文とコメントの本文が同じ書式を使う。
package mention

import (
	"fmt"
	"regexp"
	"strings"

	"github.com/google/uuid"

	"github.com/kukv/relaydesk/server/internal/domain"
)

// Kind はメンションの相手の種類。
type Kind string

const (
	KindUser  Kind = "user"
	KindTeam  Kind = "team"
	KindAgent Kind = "agent"
)

func ParseKind(raw string) (Kind, error) {
	switch k := Kind(raw); k {
	case KindUser, KindTeam, KindAgent:
		return k, nil
	}
	return "", fmt.Errorf("%w: invalid mention kind %q", domain.ErrValidation, raw)
}

func (k Kind) IsUser() bool  { return k == KindUser }
func (k Kind) IsTeam() bool  { return k == KindTeam }
func (k Kind) IsAgent() bool { return k == KindAgent }

// Mention は本文の <@kind:UUID> が指す相手。ID の意味は Kind が決める。
type Mention struct {
	Kind Kind
	ID   uuid.UUID
}

var mentionPattern = regexp.MustCompile(`<@(user|team|agent):([0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12})>`)

// Parse は本文のメンションを、出てきた順に重複を除いて返す。無ければ空のスライス。
func Parse(s string) []Mention {
	out := []Mention{}
	seen := map[Mention]bool{}
	for _, m := range mentionPattern.FindAllStringSubmatch(s, -1) {
		id, err := uuid.Parse(m[2])
		if err != nil {
			continue
		}
		x := Mention{Kind: Kind(m[1]), ID: id}
		if seen[x] {
			continue
		}
		seen[x] = true
		out = append(out, x)
	}
	return out
}

// Added は after にあって before に無いメンションを返す(編集で新しく足された相手)。
func Added(before, after string) []Mention {
	had := map[Mention]bool{}
	for _, m := range Parse(before) {
		had[m] = true
	}
	out := []Mention{}
	for _, m := range Parse(after) {
		if !had[m] {
			out = append(out, m)
		}
	}
	return out
}

// Replace は本文のメンション <@kind:UUID> をそれぞれ f の返す文字列に置き換える。メンションの書式でない部分は変えない。
func Replace(s string, f func(Mention) string) string {
	return mentionPattern.ReplaceAllStringFunc(s, func(raw string) string {
		m := mentionPattern.FindStringSubmatch(raw)
		id, err := uuid.Parse(m[2])
		if err != nil {
			return raw
		}
		return f(Mention{Kind: Kind(m[1]), ID: id})
	})
}

// Escape は本文の <@ をすべて <\@ に置き換え、メンションとして読まれないようにする。外部から取り込んだ文章に
// 含まれるメンションが、通知やエージェントの起動を引き起こさないための無効化。
func Escape(s string) string {
	return strings.ReplaceAll(s, "<@", `<\@`)
}
