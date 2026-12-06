package secretbox

import (
	"bytes"
	"errors"
	"testing"
)

func TestSealOpen(t *testing.T) {
	box, err := New(bytes.Repeat([]byte{7}, KeyBytes))
	if err != nil {
		t.Fatal(err)
	}
	sealed, err := box.Seal([]byte("segredo"), []byte("u1"))
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(sealed, []byte("segredo")) {
		t.Fatal("sealed carries the plain text")
	}
	if got, err := box.Open(sealed, []byte("u1")); err != nil || string(got) != "segredo" {
		t.Fatalf("open = %q, %v", got, err)
	}
	again, _ := box.Seal([]byte("segredo"), []byte("u1"))
	if bytes.Equal(again, sealed) {
		t.Error("each seal uses a fresh nonce")
	}

	other, _ := New(bytes.Repeat([]byte{8}, KeyBytes))
	tampered := bytes.Clone(sealed)
	tampered[len(tampered)-1] ^= 1
	for name, open := range map[string]func() ([]byte, error){
		"other context": func() ([]byte, error) { return box.Open(sealed, []byte("u2")) },
		"other key":     func() ([]byte, error) { return other.Open(sealed, []byte("u1")) },
		"tampered":      func() ([]byte, error) { return box.Open(tampered, []byte("u1")) },
		"too short":     func() ([]byte, error) { return box.Open(sealed[:5], []byte("u1")) },
	} {
		if _, err := open(); !errors.Is(err, ErrOpen) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestNewRejectsWrongKeySize(t *testing.T) {
	for _, n := range []int{0, 16, 31, 33} {
		if _, err := New(make([]byte, n)); err == nil {
			t.Errorf("key of %d bytes accepted", n)
		}
	}
}
