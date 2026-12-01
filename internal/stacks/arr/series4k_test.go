package arr

import (
	"os"
	"slices"
	"testing"

	"go.yaml.in/yaml/v3"
)

// The 4K series profile is opt in. WEB-1080p stays first, so Seerr's
// default for new series does not change.
func TestSeriesRecyclarr4KProfile(t *testing.T) {
	data, err := os.ReadFile("../../../deploy/stacks/arr/recyclarr.yml")
	if err != nil {
		t.Fatal(err)
	}
	var doc struct {
		Sonarr map[string]struct {
			QualityProfiles []struct {
				TrashID string `yaml:"trash_id"`
				Name    string `yaml:"name"`
				Upgrade struct {
					Allowed      bool   `yaml:"allowed"`
					UntilQuality string `yaml:"until_quality"`
				} `yaml:"upgrade"`
				QualitySort string `yaml:"quality_sort"`
				Qualities   []struct {
					Name      string   `yaml:"name"`
					Qualities []string `yaml:"qualities"`
				} `yaml:"qualities"`
			} `yaml:"quality_profiles"`
			CustomFormats []struct {
				TrashIDs       []string `yaml:"trash_ids"`
				AssignScoresTo []struct {
					Name  string `yaml:"name"`
					Score *int   `yaml:"score"`
				} `yaml:"assign_scores_to"`
			} `yaml:"custom_formats"`
		} `yaml:"sonarr"`
	}
	if err := yaml.Unmarshal(data, &doc); err != nil {
		t.Fatal(err)
	}
	series := doc.Sonarr["series"]
	var ids []string
	for _, p := range series.QualityProfiles {
		ids = append(ids, p.TrashID)
	}
	if !slices.Equal(ids, []string{"72dae194fc92bf828f32cde7744e51a1", "d1498e7d189fbe6c7110ceaabb7473e6", "20e0fc959f1f1704bed501f23bdae76f"}) {
		t.Fatalf("profiles = %v", ids)
	}
	uhd := series.QualityProfiles[1]
	var qualities []string
	for _, q := range uhd.Qualities {
		qualities = append(qualities, q.Name)
	}
	if uhd.Name != films4KProfile || !uhd.Upgrade.Allowed || uhd.Upgrade.UntilQuality != "WEB 2160p" || uhd.QualitySort != "top" ||
		!slices.Equal(qualities, []string{"Bluray-2160p", "WEB 2160p", "WEB 1080p"}) {
		t.Fatalf("4K profile = %+v", uhd)
	}
	scores := map[string]int{}
	for _, format := range series.CustomFormats {
		for _, assign := range format.AssignScoresTo {
			if assign.Name != films4KProfile {
				t.Fatalf("format assigned to %q", assign.Name)
			}
			for _, id := range format.TrashIDs {
				scores[id] = 1
				if assign.Score != nil {
					scores[id] = *assign.Score
				}
			}
		}
	}
	want := map[string]int{
		"0c4b99df9206d2cfac3c05ab897dd62a": 1,      // HDR10+ Boost, guide score
		"9b27ab6498ec0f31a3353992e19434ca": -10000, // DV (w/o HDR fallback)
		"47435ece6b99a0b477caf360e79ba0bb": -10000, // x265 (HD)
	}
	if len(scores) != len(want) {
		t.Fatalf("scores = %v", scores)
	}
	for id, score := range want {
		if scores[id] != score {
			t.Fatalf("scores = %v", scores)
		}
	}
}
