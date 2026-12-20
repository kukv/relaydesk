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
	// ワークスペースから外れた人を値に持つ今の値(保存済みの値として読む)。
	currentStranger, err := person.DecodeStored(json.RawMessage(`[` + quote(stranger.String()) + `]`))
	if err != nil {
		t.Fatal(err)
	}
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
		{name: "person メンバーでなくなっても今の値なら保てる", d: person, raw: `[` + quote(stranger.String()) + `,` + quote(member.String()) + `]`, current: currentStranger, hasCurrent: true, want: `[` + quote(stranger.String()) + `,` + quote(member.String()) + `]`},
		{name: "person 今の値に無いメンバーでない人は足せない", d: person, raw: `[` + quote(stranger.String()) + `,` + quote(user.NewID().String()) + `]`, current: currentStranger, hasCurrent: true},

		{name: "url https", d: link, raw: `"https://example.com/a?b=c"`, want: `"https://example.com/a?b=c"`},
		{name: "url http", d: link, raw: `"http://example.com"`, want: `"http://example.com"`},
		{name: "url 相対", d: link, raw: `"/path"`},
		{name: "url 別のスキーム", d: link, raw: `"javascript:alert(1)"`},
		{name: "url ホストなし", d: link, raw: `"https://"`},
		{name: "url 2000 文字", d: link, raw: quote(longURL(2000)), want: quote(longURL(2000))},
		{name: "url 2001 文字", d: link, raw: quote(longURL(2001))},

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

// longURL は n 文字の https の URL を返す。
func longURL(n int) string {
	const prefix = "https://example.com/"
	return prefix + strings.Repeat("a", n-len(prefix))
}

// 選択肢の値が ID の形でなくても、無い選択肢と同じ unknown option になる(人の値の unknown user と揃える)。
func TestParseValue_MalformedOptionIsUnknown(t *testing.T) {
	for _, d := range []property.Definition{define(t, property.TypeSingleSelect, "高"), define(t, property.TypeMultiSelect, "UI")} {
		raw := `"高"`
		if d.Type.IsMultiSelect() {
			raw = `["UI"]`
		}
		_, err := d.ParseValue(json.RawMessage(raw), func(user.ID) bool { return true }, property.Value{}, false)
		if !errors.Is(err, domain.ErrValidation) || !strings.Contains(err.Error(), "unknown option") {
			t.Errorf("%s: got %v, want ErrValidation unknown option", d.Type, err)
		}
	}
}

// 保存済みの値は、選んだ後で選択肢がアーカイブされた・人がメンバーでなくなっても DecodeStored で読め、それを current に
// 渡すと同じ値を保てる。アーカイブ済みの選択肢を新しく選ぶことは引き続きできない。形の違う値は ErrValidation。
func TestDecodeStored(t *testing.T) {
	member := func(user.ID) bool { return true }
	single := define(t, property.TypeSingleSelect, "高", "低")
	low := quote(single.Options[1].ID.String())
	stored := mustValue(t, single, low).JSON()
	archived := archive(t, single, 1)

	current, err := archived.DecodeStored(stored)
	if err != nil {
		t.Fatalf("DecodeStored after archive: %v", err)
	}
	v, err := archived.ParseValue(json.RawMessage(low), member, current, true)
	if err != nil || string(v.JSON()) != low {
		t.Errorf("keep archived current: %s, %v", v.JSON(), err)
	}
	other, _ := archived.DecodeStored(json.RawMessage(quote(single.Options[0].ID.String())))
	if _, err := archived.ParseValue(json.RawMessage(low), member, other, true); !errors.Is(err, domain.ErrValidation) {
		t.Errorf("newly choose archived: got %v, want ErrValidation", err)
	}

	multi := define(t, property.TypeMultiSelect, "UI", "API")
	both := `[` + quote(multi.Options[0].ID.String()) + `,` + quote(multi.Options[1].ID.String()) + `]`
	multiArchived := archive(t, multi, 0)
	cur, err := multiArchived.DecodeStored(mustValue(t, multi, both).JSON())
	if err != nil {
		t.Fatalf("DecodeStored multi: %v", err)
	}
	if _, err := multiArchived.ParseValue(json.RawMessage(both), member, cur, true); err != nil {
		t.Errorf("keep archived multi current: %v", err)
	}

	// 人の値はメンバーかを見ない。
	person := define(t, property.TypePerson)
	gone := `[` + quote(user.NewID().String()) + `]`
	if v, err := person.DecodeStored(json.RawMessage(gone)); err != nil || string(v.JSON()) != gone {
		t.Errorf("DecodeStored person: %s, %v", v.JSON(), err)
	}

	for _, c := range []struct {
		d   property.Definition
		raw string
	}{
		{single, `["` + single.Options[0].ID.String() + `"]`},
		{single, `"高"`},
		{multi, `"x"`},
		{person, `["alice"]`},
		{define(t, property.TypeDate), `"2026-02-30"`},
		{define(t, property.TypeCheckbox), `"true"`},
		{define(t, property.TypeNumber), `null`},
	} {
		if _, err := c.d.DecodeStored(json.RawMessage(c.raw)); !errors.Is(err, domain.ErrValidation) {
			t.Errorf("DecodeStored %s %s: got %v, want ErrValidation", c.d.Type, c.raw, err)
		}
	}
}

// text・url の値は SHA-256 の 16 進に置き換わり、元の値が同じときだけ等しい。空の値は空のまま、置き換え済みの値と
// ほかの型の値はそのまま。
func TestValue_Hashed(t *testing.T) {
	text := define(t, property.TypeText)
	link := define(t, property.TypeURL)
	a := mustValue(t, text, `"メモ\u0001"`).Hashed()
	if !a.IsHashed() || strings.Contains(string(a.JSON()), "メモ") || len(a.JSON()) != 64+2 {
		t.Fatalf("Hashed = %s (hashed %v)", a.JSON(), a.IsHashed())
	}
	if b := mustValue(t, text, `"メモ\u0001"`).Hashed(); string(a.JSON()) != string(b.JSON()) {
		t.Errorf("same text hashed differently: %s, %s", a.JSON(), b.JSON())
	}
	if b := mustValue(t, text, `"メモ"`).Hashed(); string(a.JSON()) == string(b.JSON()) {
		t.Errorf("different text hashed the same: %s", a.JSON())
	}
	if again := a.Hashed(); string(again.JSON()) != string(a.JSON()) {
		t.Errorf("Hashed twice = %s, want %s", again.JSON(), a.JSON())
	}
	if e := mustValue(t, text, `""`).Hashed(); !e.IsHashed() || string(e.JSON()) != `""` {
		t.Errorf("empty text hashed = %s", e.JSON())
	}
	if u := mustValue(t, link, `"https://example.com/a"`).Hashed(); !u.IsHashed() || strings.Contains(string(u.JSON()), "example") {
		t.Errorf("url hashed = %s", u.JSON())
	}
	n := mustValue(t, define(t, property.TypeNumber), `5`)
	if h := n.Hashed(); h.IsHashed() || string(h.JSON()) != `5` {
		t.Errorf("number hashed = %s (hashed %v)", h.JSON(), h.IsHashed())
	}
}

// 置き換え済みの値は、空か SHA-256 の 16 進の文字列で、text・url の型のときだけ読める。
func TestDecodeHashed(t *testing.T) {
	text := define(t, property.TypeText)
	h := mustValue(t, text, `"メモ"`).Hashed()
	got, err := text.DecodeHashed(h.JSON())
	if err != nil || !got.IsHashed() || string(got.JSON()) != string(h.JSON()) {
		t.Fatalf("DecodeHashed = %s (hashed %v), %v", got.JSON(), got.IsHashed(), err)
	}
	if e, err := text.DecodeHashed(json.RawMessage(`""`)); err != nil || !e.IsHashed() || string(e.JSON()) != `""` {
		t.Errorf("DecodeHashed empty = %s, %v", e.JSON(), err)
	}
	for _, c := range []struct {
		d   property.Definition
		raw string
	}{
		{text, `"メモ"`},
		{text, quote(strings.Repeat("g", 64))},
		{text, quote(strings.Repeat("A", 64))},
		{text, quote(strings.Repeat("a", 63))},
		{text, `null`},
		{text, `1`},
		{define(t, property.TypeNumber), string(h.JSON())},
	} {
		if _, err := c.d.DecodeHashed(json.RawMessage(c.raw)); !errors.Is(err, domain.ErrValidation) {
			t.Errorf("DecodeHashed %s %s: got %v, want ErrValidation", c.d.Type, c.raw, err)
		}
	}
}
