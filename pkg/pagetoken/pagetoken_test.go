package pagetoken

import (
	"errors"
	"testing"

	"github.com/pitabwire/util"
)

func TestRoundTrip(t *testing.T) {
	id := util.IDString()
	got, err := Decode(Encode(id))
	if err != nil || got != id {
		t.Fatalf("Decode(Encode(%q)) = %q, %v", id, got, err)
	}
	if got, err := Decode(""); err != nil || got != "" {
		t.Fatalf("empty token = %q, %v", got, err)
	}
}

func TestDecodeRejectsForeignTokens(t *testing.T) {
	for _, tok := range []string{"!!!", Encode("1 OR 1=1"), Encode("not-an-xid")} {
		if _, err := Decode(tok); !errors.Is(err, ErrInvalid) {
			t.Fatalf("Decode(%q) err = %v, want ErrInvalid", tok, err)
		}
	}
}

func TestSize(t *testing.T) {
	cases := map[int32]int{0: DefaultSize, -3: DefaultSize, 1: 1, 200: 200, 5000: MaxSize}
	for in, want := range cases {
		if got := Size(in); got != want {
			t.Fatalf("Size(%d) = %d, want %d", in, got, want)
		}
	}
}

func TestNext(t *testing.T) {
	ids := []string{"c", "b", "a"}
	if keep, next := Next(ids, 3); keep != 3 || next != "" {
		t.Fatalf("last page: keep=%d next=%q", keep, next)
	}
	if keep, next := Next(ids, 2); keep != 2 || next != Encode("b") {
		t.Fatalf("full page: keep=%d next=%q", keep, next)
	}
}
