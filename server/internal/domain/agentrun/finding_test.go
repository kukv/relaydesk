package agentrun_test

import (
	"errors"
	"strings"
	"testing"

	"github.com/kukv/relaydesk/server/internal/domain"
	"github.com/kukv/relaydesk/server/internal/domain/agentrun"
)

func finding(path string, line int, body string, sev agentrun.Severity) agentrun.Finding {
	return agentrun.Finding{Path: path, Line: line, Body: body, Severity: sev}
}

func TestNewFindings(t *testing.T) {
	ok := finding("a/b.go", 3, "直す", agentrun.SeverityMust)
	many := func(n int) []agentrun.Finding {
		out := make([]agentrun.Finding, n)
		for i := range out {
			out[i] = ok
		}
		return out
	}
	for name, raw := range map[string][]agentrun.Finding{
		"0 件":         nil,
		"30 件":        many(30),
		"1,500 文字":    {finding("a.go", 1, strings.Repeat("あ", 1500), agentrun.SeverityOptional)},
		"1 行目":        {finding("a.go", 1, "x", agentrun.SeverityMust)},
		"点を含むパス":      {finding("a/.github/x..y", 1, "x", agentrun.SeverityMust)},
		"相対パスの先頭が ./": {finding("./a.go", 1, "x", agentrun.SeverityMust)},
	} {
		got, err := agentrun.NewFindings(raw)
		if err != nil || len(got) != len(raw) {
			t.Errorf("%s: NewFindings = %v, %v", name, got, err)
		}
	}

	for name, raw := range map[string][]agentrun.Finding{
		"31 件":      many(31),
		"1,501 文字":  {finding("a.go", 1, strings.Repeat("あ", 1501), agentrun.SeverityMust)},
		"空白だけの文":    {finding("a.go", 1, " \n\t　", agentrun.SeverityMust)},
		"0 行目":      {finding("a.go", 0, "x", agentrun.SeverityMust)},
		"絶対パス":      {finding("/etc/x", 1, "x", agentrun.SeverityMust)},
		"親へのパス":     {finding("../x", 1, "x", agentrun.SeverityMust)},
		"途中に親へのパス":  {finding("a/../../x", 1, "x", agentrun.SeverityMust)},
		"空のパス":      {finding("", 1, "x", agentrun.SeverityMust)},
		"空白だけのパス":   {finding("  ", 1, "x", agentrun.SeverityMust)},
		"改行を含むパス":   {finding("a\nb.go", 1, "x", agentrun.SeverityMust)},
		"復帰を含むパス":   {finding("a\rb.go", 1, "x", agentrun.SeverityMust)},
		"タブを含むパス":   {finding("a\tb.go", 1, "x", agentrun.SeverityMust)},
		"DEL を含むパス": {finding("a\x7fb.go", 1, "x", agentrun.SeverityMust)},
		"C1 の制御文字":  {finding("a\u0085b.go", 1, "x", agentrun.SeverityMust)},
		"バッククォート":   {finding("a`b.go", 1, "x", agentrun.SeverityMust)},
		"知らない種類":    {finding("a.go", 1, "x", agentrun.Severity("nit"))},
		"種類が空":      {finding("a.go", 1, "x", "")},
	} {
		if _, err := agentrun.NewFindings(raw); !errors.Is(err, domain.ErrValidation) {
			t.Errorf("%s: err = %v, want ErrValidation", name, err)
		}
	}

	// 文に何番目かを入れる。
	for _, bad := range []agentrun.Finding{
		finding("a.go", 0, "x", agentrun.SeverityMust), finding("a\nb.go", 1, "x", agentrun.SeverityMust), finding("a`b.go", 1, "x", agentrun.SeverityMust),
	} {
		_, err := agentrun.NewFindings([]agentrun.Finding{ok, ok, bad})
		if err == nil || !strings.Contains(err.Error(), "finding 3:") {
			t.Errorf("%+v: err = %v, want a message that names the 3rd finding", bad, err)
		}
	}
}

func TestParseSeverity(t *testing.T) {
	for raw, must := range map[string]bool{"must": true, "optional": false} {
		got, err := agentrun.ParseSeverity(raw)
		if err != nil || string(got) != raw || got.IsMust() != must {
			t.Errorf("ParseSeverity(%q) = %q, %v", raw, got, err)
		}
	}
	for _, raw := range []string{"", "Must", "nit"} {
		if _, err := agentrun.ParseSeverity(raw); !errors.Is(err, domain.ErrValidation) {
			t.Errorf("ParseSeverity(%q) err = %v, want ErrValidation", raw, err)
		}
	}
}

func TestRunReview_MustAndCounts(t *testing.T) {
	r := agentrun.RunReview{Findings: []agentrun.Finding{
		finding("a.go", 1, "1", agentrun.SeverityMust),
		finding("b.go", 2, "2", agentrun.SeverityOptional),
		finding("c.go", 3, "3", agentrun.SeverityMust),
	}}
	must := r.Must()
	if len(must) != 2 || must[0].Body != "1" || must[1].Body != "3" {
		t.Errorf("Must = %v", must)
	}
	if m, o := r.Counts(); m != 2 || o != 1 {
		t.Errorf("Counts = %d, %d, want 2, 1", m, o)
	}
	if m, o := (agentrun.RunReview{}).Counts(); m != 0 || o != 0 {
		t.Errorf("empty Counts = %d, %d", m, o)
	}
}
