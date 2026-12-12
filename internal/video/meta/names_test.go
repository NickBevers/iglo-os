package meta

import (
	"slices"
	"testing"

	"iglo/internal/video"
)

func TestAnimeReleaseNames(t *testing.T) {
	tests := []struct {
		stem     string
		absolute int
		season   int
		title    string
	}{
		{"[SubsPlease] Show - 13 (1080p) [ABCD1234]", 13, 0, ""},
		{"[Erai-raws] Show - 13 [1080p][Multiple Subtitle][ABCD1234]", 13, 0, ""},
		{"[Erai-raws] Show - 13v2 [1080p](HEVC)[ACBD1234]", 13, 0, ""},
		{"[Group] Show - 13v2 - The Story [1080p] (HEVC)", 13, 0, "The Story"},
		{"[Group] Show S2 - 05 [1080p]", 5, 2, ""},
		{"[Group] Show Season 2 - 05v2 (1080p) [ABCD1234]", 5, 2, ""},
		{"[Group] Show - 05 [1080p]", 5, 0, ""},
	}
	for _, tt := range tests {
		t.Run(tt.stem, func(t *testing.T) {
			n := ParseName(tt.stem+".mkv", video.Anime)
			if n.SeriesTitle != "Show" || len(n.Episodes) != 1 {
				t.Fatalf("parsed %+v", n)
			}
			e := n.Episodes[0]
			if e.Absolute == nil || *e.Absolute != tt.absolute || tt.title != "" && e.Title != tt.title {
				t.Fatalf("parsed episode %+v", e)
			}
			if tt.season == 0 {
				if e.Season != nil || e.Number != nil {
					t.Fatalf("expected absolute numbering, got %+v", e)
				}
			} else if e.Season == nil || *e.Season != tt.season || e.Number == nil || *e.Number != tt.absolute {
				t.Fatalf("expected seasonal numbering, got %+v", e)
			}
		})
	}
}

func TestMultiEpisodeNames(t *testing.T) {
	tests := []struct {
		code string
		want []int
	}{
		{"S01E01-03", []int{1, 2, 3}},
		{"S01E01-E03", []int{1, 2, 3}},
		{"S01E01E02E03", []int{1, 2, 3}},
		{"S01E01-02-03", []int{1, 2, 3}},
		{"S01E01-E02-E03", []int{1, 2, 3}},
		{"S01E01E03", []int{1, 3}},
		{"S01E20-21", []int{20, 21}},
		{"S01E01-20", []int{1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12, 13, 14, 15, 16, 17, 18, 19, 20}},
		{"S01E01-21", []int{1}},
		{"S01E01-02-25", []int{1}},
	}
	for _, tt := range tests {
		t.Run(tt.code, func(t *testing.T) {
			name := ParseName("Show/Season 1/Show - "+tt.code+" - Title.mkv", video.Series)
			var got []int
			for _, e := range name.Episodes {
				if e.Season == nil || *e.Season != 1 || e.Number == nil || e.Title != "Title" {
					t.Fatalf("parsed episode %+v", e)
				}
				got = append(got, *e.Number)
			}
			if !slices.Equal(got, tt.want) {
				t.Fatalf("episodes %v, want %v", got, tt.want)
			}
		})
	}
}
