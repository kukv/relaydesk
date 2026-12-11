package property_test

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/kukv/relaydesk/server/internal/domain"
	"github.com/kukv/relaydesk/server/internal/domain/access"
	"github.com/kukv/relaydesk/server/internal/domain/property"
	"github.com/kukv/relaydesk/server/internal/domain/user"
)

func define(t *testing.T, typ property.Type, opts ...string) property.Definition {
	t.Helper()
	in := make([]property.OptionInput, 0, len(opts))
	for _, o := range opts {
		in = append(in, newOption(t, o))
	}
	d, err := property.CreateShared(scopeOf(access.RoleAdmin), name(t, string(typ)), typ, in)
	if err != nil {
		t.Fatal(err)
	}
	return d
}

// archive は i 番目の選択肢をアーカイブした定義を返す。
func archive(t *testing.T, d property.Definition, i int) property.Definition {
	t.Helper()
	in := make([]property.OptionInput, 0, len(d.Options))
	for j, o := range d.Options {
		k := keep(o)
		k.Archived = k.Archived || j == i
		in = append(in, k)
	}
	got, err := d.UpdateShared(scopeOf(access.RoleAdmin), d.Name, in, d.Archived)
	if err != nil {
		t.Fatal(err)
	}
	return got
}

func mustValue(t *testing.T, d property.Definition, raw string) property.Value {
	t.Helper()
	v, err := d.ParseValue(json.RawMessage(raw), func(user.ID) bool { return true }, property.Value{}, false)
	if err != nil {
		t.Fatal(err)
	}
	return v
}

func quote(s string) string {
	b, _ := json.Marshal(s)
	return string(b)
}

func TestParseValue(t *testing.T) {
	member, stranger := user.NewID(), user.NewID()
	isMember := func(id user.ID) bool { return id == member }

	single := define(t, property.TypeSingleSelect, "高", "中", "低")
	a, b, c := single.Options[0].ID.String(), single.Options[1].ID.String(), single.Options[2].ID.String()
	currentB := mustValue(t, single, quote(b))
	singleArchivedB := archive(t, single, 1)

	multi := define(t, property.TypeMultiSelect, "UI", "API", "DB")
	ma, mb, mc := multi.Options[0].ID.String(), multi.Options[1].ID.String(), multi.Options[2].ID.String()
	currentMB := mustValue(t, multi, `[`+quote(mb)+`]`)
	multiArchivedB := archive(t, multi, 1)

	text := define(t, property.TypeText)
	number := define(t, property.TypeNumber)
	date := define(t, property.TypeDate)
	person := define(t, property.TypePerson)
	link := define(t, property.TypeURL)
	checkbox := define(t, property.TypeCheckbox)

	cases := []struct {
		name       string
		d          property.Definition
		raw        string
		current    property.Value
		hasCurrent bool
		want       string // 空なら ErrValidation を期待する
	}{
		{name: "text", d: text, raw: `"メモ"`, want: `"メモ"`},
		{name: "text 空文字", d: text, raw: `""`, want: `""`},
		{name: "text 2000 文字", d: text, raw: quote(strings.Repeat("あ", 2000)), want: quote(strings.Repeat("あ", 2000))},
		{name: "text 2001 文字", d: text, raw: quote(strings.Repeat("あ", 2001))},
		{name: "text に数値", d: text, raw: `1`},
		{name: "text に null", d: text, raw: `null`},

		{name: "number", d: number, raw: `3.5`, want: `3.5`},
		{name: "number 負", d: number, raw: `-2`, want: `-2`},
		{name: "number 範囲外", d: number, raw: `1e400`},
		{name: "number に文字列", d: number, raw: `"3"`},
		{name: "number に null", d: number, raw: `null`},

		{name: "date", d: date, raw: `"2026-12-11"`, want: `"2026-12-11"`},
		{name: "date うるう日", d: date, raw: `"2028-02-29"`, want: `"2028-02-29"`},
		{name: "date 存在しない日", d: date, raw: `"2026-02-30"`},
		{name: "date 時刻つき", d: date, raw: `"2026-12-11T00:00:00Z"`},

		{name: "single_select", d: single, raw: quote(a), want: quote(a)},
		{name: "single_select 別の選択肢", d: single, raw: quote(c), want: quote(c)},
		{name: "single_select 無い選択肢", d: single, raw: quote(property.NewOptionID().String())},
		{name: "single_select ID でない", d: single, raw: `"高"`},
		{name: "single_select アーカイブ済みは新しく選べない", d: singleArchivedB, raw: quote(b)},
		{name: "single_select アーカイブ済みでも今の値なら保てる", d: singleArchivedB, raw: quote(b), current: currentB, hasCurrent: true, want: quote(b)},
		{name: "single_select 今の値と違うアーカイブ済み", d: singleArchivedB, raw: quote(b), current: mustValue(t, single, quote(a)), hasCurrent: true},

		{name: "multi_select", d: multi, raw: `[` + quote(ma) + `,` + quote(mc) + `]`, want: `[` + quote(ma) + `,` + quote(mc) + `]`},
		{name: "multi_select 空", d: multi, raw: `[]`, want: `[]`},
		{name: "multi_select 重複", d: multi, raw: `[` + quote(ma) + `,` + quote(ma) + `]`},
		{name: "multi_select 無い選択肢", d: multi, raw: `[` + quote(property.NewOptionID().String()) + `]`},
		{name: "multi_select アーカイブ済みは新しく足せない", d: multiArchivedB, raw: `[` + quote(mb) + `]`},
		{name: "multi_select アーカイブ済みでも今の値なら保てる", d: multiArchivedB, raw: `[` + quote(mb) + `,` + quote(ma) + `]`, current: currentMB, hasCurrent: true, want: `[` + quote(mb) + `,` + quote(ma) + `]`},
		{name: "multi_select 配列でない", d: multi, raw: quote(ma)},

		{name: "person", d: person, raw: `[` + quote(member.String()) + `]`, want: `[` + quote(member.String()) + `]`},
		{name: "person 空", d: person, raw: `[]`, want: `[]`},
		{name: "person メンバーでない", d: person, raw: `[` + quote(stranger.String()) + `]`},
		{name: "person 重複", d: person, raw: `[` + quote(member.String()) + `,` + quote(member.String()) + `]`},
		{name: "person ID でない", d: person, raw: `["alice"]`},

		{name: "url https", d: link, raw: `"https://example.com/a?b=c"`, want: `"https://example.com/a?b=c"`},
		{name: "url http", d: link, raw: `"http://example.com"`, want: `"http://example.com"`},
		{name: "url 相対", d: link, raw: `"/path"`},
		{name: "url 別のスキーム", d: link, raw: `"javascript:alert(1)"`},
		{name: "url ホストなし", d: link, raw: `"https://"`},

		{name: "checkbox true", d: checkbox, raw: `true`, want: `true`},
		{name: "checkbox false", d: checkbox, raw: `false`, want: `false`},
		{name: "checkbox に文字列", d: checkbox, raw: `"true"`},
		{name: "checkbox に null", d: checkbox, raw: `null`},
	}
	for _, tc := range cases {
		v, err := tc.d.ParseValue(json.RawMessage(tc.raw), isMember, tc.current, tc.hasCurrent)
		if tc.want == "" {
			if !errors.Is(err, domain.ErrValidation) {
				t.Errorf("%s: got %v (%s), want ErrValidation", tc.name, err, v.JSON())
			}
			continue
		}
		if err != nil {
			t.Errorf("%s: %v", tc.name, err)
			continue
		}
		if got := string(v.JSON()); got != tc.want {
			t.Errorf("%s: JSON = %s, want %s", tc.name, got, tc.want)
		}
	}
}
