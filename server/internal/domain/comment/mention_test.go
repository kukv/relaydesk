package comment_test

import (
	"slices"
	"testing"

	"github.com/google/uuid"

	"github.com/kukv/relaydesk/server/internal/domain/comment"
)

func mustBody(t *testing.T, raw string) comment.Body {
	t.Helper()
	b, err := comment.NewBody(raw)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestParseMentions(t *testing.T) {
	u, tm, ag := uuid.New(), uuid.New(), uuid.New()
	upper := uuid.New()

	tests := []struct {
		name string
		body string
		want []comment.Mention
	}{
		{
			"3 種類を出てきた順に", "<@agent:" + ag.String() + "> <@user:" + u.String() + "> <@team:" + tm.String() + ">",
			[]comment.Mention{{Kind: comment.MentionAgent, ID: ag}, {Kind: comment.MentionUser, ID: u}, {Kind: comment.MentionTeam, ID: tm}},
		},
		{
			"重複は 1 件", "<@user:" + u.String() + "> と <@user:" + u.String() + ">",
			[]comment.Mention{{Kind: comment.MentionUser, ID: u}},
		},
		{
			"同じ ID でも種類が違えば別", "<@user:" + u.String() + "><@team:" + u.String() + ">",
			[]comment.Mention{{Kind: comment.MentionUser, ID: u}, {Kind: comment.MentionTeam, ID: u}},
		},
		{
			"大文字の UUID も同じ相手", "<@user:" + u.String() + "> <@user:" + upperOf(u) + ">",
			[]comment.Mention{{Kind: comment.MentionUser, ID: u}},
		},
		{"大文字の UUID", "<@user:" + upperOf(upper) + ">", []comment.Mention{{Kind: comment.MentionUser, ID: upper}}},
		{"不正な UUID", "<@user:not-a-uuid>", nil},
		{"閉じ忘れ", "<@user:" + u.String(), nil},
		{"未知の種類", "<@group:" + u.String() + ">", nil},
		{"メンション無し", "ただの本文", nil},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := comment.ParseMentions(mustBody(t, tt.body))
			if got == nil {
				t.Fatal("nil を返している(空のスライスであるべき)")
			}
			if !slices.Equal(got, append([]comment.Mention{}, tt.want...)) {
				t.Errorf("got %v, want %v", got, tt.want)
			}
		})
	}
}

func upperOf(id uuid.UUID) string {
	s := []byte(id.String())
	for i, c := range s {
		if c >= 'a' && c <= 'f' {
			s[i] = c - 32
		}
	}
	return string(s)
}

func TestAddedMentions(t *testing.T) {
	a, b, c := uuid.New(), uuid.New(), uuid.New()
	before := mustBody(t, "<@user:"+a.String()+"> <@team:"+b.String()+">")
	after := mustBody(t, "<@team:"+b.String()+"> <@user:"+c.String()+"> <@user:"+a.String()+">")

	got := comment.AddedMentions(before, after)
	want := []comment.Mention{{Kind: comment.MentionUser, ID: c}}
	if !slices.Equal(got, want) {
		t.Errorf("got %v, want %v", got, want)
	}
	if got := comment.AddedMentions(after, before); len(got) != 0 || got == nil {
		t.Errorf("減ったときは空のスライス: got %v", got)
	}
}
