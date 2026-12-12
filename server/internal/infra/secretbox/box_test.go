package secretbox

import (
	"bytes"
	"testing"
)

func newTestBox(t *testing.T) *Box {
	t.Helper()
	b, err := New(bytes.Repeat([]byte{7}, 32))
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestNew_KeyLength(t *testing.T) {
	for _, n := range []int{0, 31, 33} {
		if _, err := New(make([]byte, n)); err == nil {
			t.Errorf("%d バイトの鍵でエラーにならない", n)
		}
	}
}

func TestBox_RoundTrip(t *testing.T) {
	b := newTestBox(t)
	plain, aad := []byte("secret"), []byte("aad")
	s1, err := b.Seal(plain, aad)
	if err != nil {
		t.Fatal(err)
	}
	s2, err := b.Seal(plain, aad)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Equal(s1, s2) {
		t.Error("同じ平文の封が同じバイト列になった")
	}
	got, err := b.Open(s1, aad)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, plain) {
		t.Errorf("Open = %q", got)
	}
}

func TestBox_WrongAAD(t *testing.T) {
	b := newTestBox(t)
	s, _ := b.Seal([]byte("secret"), []byte("a"))
	if _, err := b.Open(s, []byte("b")); err == nil {
		t.Fatal("別の AAD でエラーにならない")
	}
}

func TestBox_Tampered(t *testing.T) {
	b := newTestBox(t)
	s, _ := b.Seal([]byte("secret"), nil)
	s[len(s)-1] ^= 1
	if _, err := b.Open(s, nil); err == nil {
		t.Fatal("改ざんでエラーにならない")
	}
}

func TestBox_Short(t *testing.T) {
	b := newTestBox(t)
	for _, n := range []int{0, 11, 12, 27} {
		if _, err := b.Open(make([]byte, n), nil); err == nil {
			t.Errorf("%d バイトでエラーにならない", n)
		}
	}
}
