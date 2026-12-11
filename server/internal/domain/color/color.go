// Package color は表示色の値オブジェクトを定義する。
package color

import (
	"fmt"
	"regexp"
	"strings"

	"github.com/kukv/relaydesk/server/internal/domain"
)

var pattern = regexp.MustCompile(`^#[0-9a-fA-F]{6}$`)

// Color は "#" と 16 進 6 桁の色。小文字に正規化して持つ。
type Color struct {
	v string
}

func New(raw string) (Color, error) {
	if !pattern.MatchString(raw) {
		return Color{}, fmt.Errorf("%w: color must be # followed by 6 hex digits", domain.ErrValidation)
	}
	return Color{v: strings.ToLower(raw)}, nil
}

func (c Color) String() string {
	return c.v
}
