package main

import (
	"flag"
	"testing"

	"github.com/krish2005tech/burrow/internal/token"
)

func TestSingleOwner(t *testing.T) {
	store := token.NewStore(t.TempDir())
	guest, _, err := store.CreateGuest(token.MaxGuestTTL)
	if err != nil {
		t.Fatal(err)
	}
	first, _, err := createOwner(store, "a", false)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := createOwner(store, "b", false); err == nil {
		t.Error("second owner accepted")
	}
	second, _, err := createOwner(store, "b", true)
	if err != nil {
		t.Fatal(err)
	}
	for tok, want := range map[string]bool{first: false, second: true, guest: true} {
		if _, ok, _ := store.Authenticate(tok); ok != want {
			t.Errorf("after replacing: accepted = %v, want %v", ok, want)
		}
	}
}

func TestFlagsOverrideEnvironment(t *testing.T) {
	t.Setenv("BURROWD_MAX_STREAMS", "7")
	t.Setenv("BURROWD_ADDR", ":1")
	fs := flag.NewFlagSet("", flag.ContinueOnError)
	streams := fs.Int("max-streams", 1, "")
	addr := fs.String("addr", "", "")
	if err := parse(fs, []string{"--addr", ":2"}); err != nil {
		t.Fatal(err)
	}
	if *streams != 7 || *addr != ":2" {
		t.Errorf("streams = %d, addr = %q", *streams, *addr)
	}
	t.Setenv("BURROWD_MAX_STREAMS", "many")
	if err := parse(fs, nil); err == nil {
		t.Error("invalid environment value accepted")
	}
}

func TestValidDomain(t *testing.T) {
	for d, want := range map[string]bool{
		"example.com": true, "t.my-site.co.uk": true, "example.xn--p1ai": true,
		"": false, "localhost": false, "https://example.com": false, "*.example.com": false,
		"example.com:443": false, "10.0.0.1": false, "-a.com": false,
	} {
		if got := validDomain.MatchString(d); got != want {
			t.Errorf("%q: got %v, want %v", d, got, want)
		}
	}
}
