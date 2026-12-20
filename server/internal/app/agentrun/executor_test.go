package appagentrun_test

import (
	"bytes"
	"encoding/json"
	"testing"

	appagentrun "github.com/kukv/relaydesk/server/internal/app/agentrun"
)

// sanitizedQ は content を sanitizeTurn で直し、直した JSON と入力の q の文字列を返す。
func sanitizedQ(t *testing.T, content string) (json.RawMessage, string) {
	t.Helper()
	got, err := appagentrun.SanitizeTurn(json.RawMessage(content))
	if err != nil {
		t.Fatal(err)
	}
	var v struct {
		Input struct {
			Q string `json:"q"`
		} `json:"input"`
	}
	if err := json.Unmarshal(got, &v); err != nil {
		t.Fatal(err)
	}
	return got, v.Input.Q
}

// 対のないサロゲートは jsonb が受け付けないので U+FFFD にする(大文字のエスケープ・後ろだけのサロゲートも)。
func TestSanitizeTurn_LoneSurrogate(t *testing.T) {
	for in, want := range map[string]string{
		`{"input":{"q":"a\ud83db"}}`: "a\uFFFDb",
		`{"input":{"q":"a\uD83Db"}}`: "a\uFFFDb",
		`{"input":{"q":"\uDE00x"}}`:  "\uFFFDx",
	} {
		raw, got := sanitizedQ(t, in)
		if got != want {
			t.Errorf("%s: q = %q, want %q", in, got, want)
		}
		if bytes.Contains(bytes.ToLower(raw), []byte(`\ud`)) {
			t.Errorf("%s: sanitized %s still has a surrogate escape", in, raw)
		}
	}
}

// 対になったサロゲートと、エスケープしたバックスラッシュに続く ud83d は中身を変えない。
func TestSanitizeTurn_PairAndEscapedBackslashKept(t *testing.T) {
	if _, got := sanitizedQ(t, `{"input":{"q":"\ud83d\ude00"}}`); got != "😀" {
		t.Errorf("pair: q = %q, want 😀", got)
	}
	if _, got := sanitizedQ(t, `{"input":{"q":"\\ud83d"}}`); got != `\ud83d` {
		t.Errorf("escaped backslash: q = %q, want the 6 characters \\ud83d", got)
	}
}

// NUL は今までどおり除く。
func TestSanitizeTurn_DropsNUL(t *testing.T) {
	if _, got := sanitizedQ(t, `{"input":{"q":"a\u0000b"}}`); got != "ab" {
		t.Errorf("q = %q, want ab", got)
	}
}
