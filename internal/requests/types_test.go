package requests

import (
	"strings"
	"testing"
)

func TestSearchValidation(t *testing.T) {
	for _, test := range []struct {
		kind  Kind
		query string
		valid bool
	}{
		{Film, "  Spirited Away  ", true},
		{Series, strings.Repeat("é", 120), true},
		{Series, strings.Repeat("é", 121), false},
		{Series, " 	 ", false},
		{Film, "a\x00b", false},
		{"music", "Cowboy Bebop", false},
	} {
		in := Search{test.kind, test.query}
		if err := in.Validate(); (err == nil) != test.valid {
			t.Errorf("%+v: %v", test, err)
		}
		if test.valid && in.Query != strings.TrimSpace(test.query) {
			t.Errorf("query was not trimmed: %q", in.Query)
		}
	}
}

func TestAddValidation(t *testing.T) {
	for _, test := range []struct {
		input Add
		valid bool
	}{
		{Add{Anime: new(false), Kind: Film, ID: 1}, true},
		{Add{Anime: new(false), Kind: Film, ID: 2147483647, FourK: true}, true},
		{Add{Anime: new(false), Kind: Film, ID: 2147483648}, false},
		{Add{Anime: new(false), Kind: Film, ID: 0}, false},
		{Add{Anime: new(false), Kind: Film, ID: 1, Seasons: "all"}, false},
		{Add{Anime: new(false), Kind: Series, ID: 2, Seasons: "first"}, true},
		{Add{Anime: new(false), Kind: Series, ID: 2, Seasons: "all"}, true},
		{Add{Anime: new(false), Kind: Series, ID: 2, Seasons: "none"}, false},
		{Add{Anime: new(false), Kind: Series, ID: 2}, false},
		{Add{Anime: new(false), Kind: Series, ID: 2, Seasons: "first", FourK: true}, false},
		{Add{Anime: new(false), Kind: "music", ID: 2}, false},
		{Add{Kind: Film, ID: 2}, false},
		{Add{Anime: new(true), Kind: Film, ID: 2}, true},
		{Add{Anime: new(true), Kind: Film, ID: 2, FourK: true}, false},
	} {
		if err := test.input.Validate(); (err == nil) != test.valid {
			t.Errorf("%+v: %v", test, err)
		}
	}
}

func TestDecodeRejectsUnexpectedJSON(t *testing.T) {
	for _, body := range []string{
		`{"kind":"film","id":1,"rootFolderPath":"/other"}`,
		`{"kind":"film","id":1} {}`,
		`{"kind":"film","id":1`,
		`{"kind":"film","id":1,"anime":"true"}`,
	} {
		var in Add
		if err := Decode(strings.NewReader(body), &in); err == nil {
			t.Errorf("accepted %s", body)
		}
	}
}
