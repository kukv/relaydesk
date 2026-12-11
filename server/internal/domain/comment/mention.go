package comment

import (
	"fmt"
	"regexp"

	"github.com/google/uuid"

	"github.com/kukv/relaydesk/server/internal/domain"
)

// MentionKind はメンションの相手の種類。
type MentionKind string

const (
	MentionUser  MentionKind = "user"
	MentionTeam  MentionKind = "team"
	MentionAgent MentionKind = "agent"
)

func ParseMentionKind(raw string) (MentionKind, error) {
	switch k := MentionKind(raw); k {
	case MentionUser, MentionTeam, MentionAgent:
		return k, nil
	}
	return "", fmt.Errorf("%w: invalid mention kind %q", domain.ErrValidation, raw)
}

func (k MentionKind) IsUser() bool  { return k == MentionUser }
func (k MentionKind) IsTeam() bool  { return k == MentionTeam }
func (k MentionKind) IsAgent() bool { return k == MentionAgent }

// Mention は本文の <@kind:UUID> が指す相手。ID の意味は Kind が決める。
type Mention struct {
	Kind MentionKind
	ID   uuid.UUID
}

var mentionPattern = regexp.MustCompile(`<@(user|team|agent):([0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12})>`)

// ParseMentions は本文のメンションを、出てきた順に重複を除いて返す。無ければ空のスライス。
func ParseMentions(b Body) []Mention {
	out := []Mention{}
	seen := map[Mention]bool{}
	for _, m := range mentionPattern.FindAllStringSubmatch(b.String(), -1) {
		id, err := uuid.Parse(m[2])
		if err != nil {
			continue
		}
		x := Mention{Kind: MentionKind(m[1]), ID: id}
		if seen[x] {
			continue
		}
		seen[x] = true
		out = append(out, x)
	}
	return out
}

// AddedMentions は after にあって before に無いメンションを返す(編集で新しく足された相手)。
func AddedMentions(before, after Body) []Mention {
	had := map[Mention]bool{}
	for _, m := range ParseMentions(before) {
		had[m] = true
	}
	out := []Mention{}
	for _, m := range ParseMentions(after) {
		if !had[m] {
			out = append(out, m)
		}
	}
	return out
}
