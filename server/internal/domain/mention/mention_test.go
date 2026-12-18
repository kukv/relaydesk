package mention_test

import (
	"slices"
	"testing"

	"github.com/google/uuid"

	"github.com/kukv/relaydesk/server/internal/domain/mention"
)

func TestParse(t *testing.T) {
	u, tm, ag := uuid.New(), uuid.New(), uuid.New()
	upper := uuid.New()

	tests := []struct {
		name string
		body string
		want []mention.Mention
	}{
		{
			"3 種類を出てきた順に", "<@agent:" + ag.String() + "> <@user:" + u.String() + "> <@team:" + tm.String() + ">",
			[]mention.Mention{{Kind: mention.KindAgent, ID: ag}, {Kind: mention.KindUser, ID: u}, {Kind: mention.KindTeam, ID: tm}},
		},
		{
			"重複は 1 件", "<@user:" + u.String() + "> と <@user:" + u.String() + ">",
			[]mention.Mention{{Kind: mention.KindUser, ID: u}},
		},
		{
			"同じ ID でも種類が違えば別", "<@user:" + u.String() + "><@team:" + u.String() + ">",
			[]mention.Mention{{Kind: mention.KindUser, ID: u}, {Kind: mention.KindTeam, ID: u}},
		},
		{
			"大文字の UUID も同じ相手", "<@user:" + u.String() + "> <@user:" + upperOf(u) + ">",
			[]mention.Mention{{Kind: mention.KindUser, ID: u}},
		},
		{"大文字の UUID", "<@user:" + upperOf(upper) + ">", []mention.Mention{{Kind: mention.KindUser, ID: upper}}},
		{"不正な UUID", "<@user:not-a-uuid>", nil},
		{"閉じ忘れ", "<@user:" + u.String(), nil},
		{"未知の種類", "<@group:" + u.String() + ">", nil},
		{"メンション無し", "ただの本文", nil},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := mention.Parse(tt.body)
			if got == nil {
				t.Fatal("nil を返している(空のスライスであるべき)")
			}
			if !slices.Equal(got, append([]mention.Mention{}, tt.want...)) {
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

func TestAdded(t *testing.T) {
	a, b, c := uuid.New(), uuid.New(), uuid.New()
	before := "<@user:" + a.String() + "> <@team:" + b.String() + ">"
	after := "<@team:" + b.String() + "> <@user:" + c.String() + "> <@user:" + a.String() + ">"

	got := mention.Added(before, after)
	want := []mention.Mention{{Kind: mention.KindUser, ID: c}}
	if !slices.Equal(got, want) {
		t.Errorf("got %v, want %v", got, want)
	}
	if got := mention.Added(after, before); len(got) != 0 || got == nil {
		t.Errorf("減ったときは空のスライス: got %v", got)
	}
}

func TestReplace(t *testing.T) {
	u, ag := uuid.New(), uuid.New()
	body := "<@user:" + upperOf(u) + "> さん、<@agent:" + ag.String() + "> と <@group:" + u.String() + ">"
	got := mention.Replace(body, func(m mention.Mention) string {
		return "@" + string(m.Kind) + ":" + m.ID.String()[:4]
	})
	want := "@user:" + u.String()[:4] + " さん、@agent:" + ag.String()[:4] + " と <@group:" + u.String() + ">"
	if got != want {
		t.Errorf("got %q, want %q", got, want)
	}
}

func TestEscape(t *testing.T) {
	id := uuid.New()
	if got := mention.Parse(mention.Escape("<@agent:" + id.String() + ">")); len(got) != 0 {
		t.Errorf("Parse(Escape(agent)) = %v, want 0 件", got)
	}
	both := mention.Escape("a <@user:x> <@team:y>")
	if both != `a <\@user:x> <\@team:y>` {
		t.Errorf("Escape = %q, want 両方の <@ が <\\@ になる", both)
	}
	if got := mention.Escape("メンションなし"); got != "メンションなし" {
		t.Errorf("Escape = %q, want そのまま", got)
	}
}
