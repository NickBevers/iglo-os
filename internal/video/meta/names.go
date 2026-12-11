package meta

import (
	"path/filepath"
	"regexp"
	"strconv"
	"strings"

	"iglo/internal/video"
)

var (
	filmYear     = regexp.MustCompile(`^(.+?)\s*\(((?:18|19|20)[0-9]{2})\)(?:$|[ ._\[(-].*)`)
	episodeCode  = regexp.MustCompile(`(?i)(?:^|[ ._\-])s([0-9]{1,3})(e[0-9]{1,4}(?:(?:-e?|e)[0-9]{1,4})*)(?:$|[ ._\-\[])`)
	episodePart  = regexp.MustCompile(`(?i)(-?e?)([0-9]+)`)
	seasonFolder = regexp.MustCompile(`(?i)^(?:season|series|s)[ ._-]*([0-9]{1,3})$`)
	animeSeason  = regexp.MustCompile(`(?i)^(.+?)\s+(?:season|s)[ ._-]*([0-9]{1,3})$`)
	absoluteCode = regexp.MustCompile(`(?i)^(.+?)\s+-\s+(?:e(?:p)?)?([0-9]{1,4})(?:v[0-9]+)?(?:\s+-\s+(.+?))?(?:\s*(?:\[[^\]]*\]|\([^)]*\)))*\s*$`)
	leadingTag   = regexp.MustCompile(`^(?:\[[^\]]+\]\s*)+`)
	trailingTag  = regexp.MustCompile(`(?:\s*\[[^\]]+\])+\s*$`)
)

type Episode struct {
	Season   *int
	Number   *int
	Absolute *int
	Title    string
}

type Name struct {
	Title        string
	Year         *int
	SeriesTitle  string
	SeriesYear   *int
	SeriesDir    string
	SeasonDir    string
	SeasonFolder bool
	Episodes     []Episode
}

func IsVideo(name string) bool {
	switch strings.ToLower(filepath.Ext(name)) {
	case ".mkv", ".webm", ".mp4", ".m4v", ".mov", ".avi", ".mpg", ".mpeg", ".ts", ".m2ts", ".wmv", ".flv", ".ogv":
		return true
	}
	return false
}

func ParseName(path string, kind video.LibraryKind) Name {
	stem := strings.TrimSuffix(filepath.Base(path), filepath.Ext(path))
	if kind.Films() {
		title, year := titleYear(stem)
		if folder := filepath.Dir(path); folder != "." {
			fallback, folderYear := titleYear(filepath.Base(folder))
			if title == "" {
				title = fallback
			}
			if year == nil && strings.EqualFold(title, fallback) {
				year = folderYear
			}
		}
		return Name{Title: title, Year: year}
	}
	stem = strings.TrimSpace(leadingTag.ReplaceAllString(stem, ""))
	dir := filepath.Dir(path)
	result := Name{SeriesDir: dir, SeasonDir: dir}
	var season *int
	if match := seasonFolder.FindStringSubmatch(filepath.Base(dir)); match != nil {
		season = number(match[1])
		result.SeasonFolder = true
		result.SeriesDir = filepath.Dir(dir)
	} else if strings.EqualFold(filepath.Base(dir), "specials") {
		season = new(0)
		result.SeasonFolder = true
		result.SeriesDir = filepath.Dir(dir)
	}
	if result.SeriesDir != "." {
		result.SeriesTitle, result.SeriesYear = titleYear(filepath.Base(result.SeriesDir))
	}
	if match := episodeCode.FindStringSubmatchIndex(stem); match != nil {
		season = number(stem[match[2]:match[3]])
		if result.SeriesTitle == "" {
			result.SeriesTitle = cleanTitle(stem[:match[0]])
		}
		title := cleanTitle(stem[match[1]:])
		for _, n := range episodeNumbers(stem[match[4]:match[5]]) {
			result.Episodes = append(result.Episodes, Episode{Season: season, Number: new(n), Title: title})
		}
	} else if match := absoluteCode.FindStringSubmatch(stem); kind == video.Anime && match != nil {
		title := match[1]
		episode := Episode{Season: season, Absolute: number(match[2]), Title: cleanTitle(match[3])}
		if named := animeSeason.FindStringSubmatch(title); named != nil {
			title = named[1]
			episode.Season, episode.Number = number(named[2]), number(match[2])
			if folder := animeSeason.FindStringSubmatch(result.SeriesTitle); folder != nil {
				result.SeriesTitle = cleanTitle(folder[1])
			}
		}
		if result.SeriesTitle == "" {
			result.SeriesTitle = cleanTitle(title)
		}
		result.Episodes = []Episode{episode}
	} else {
		result.Episodes = []Episode{{Season: season, Title: cleanTitle(stem)}}
	}
	if result.SeriesTitle == "" {
		result.SeriesTitle = cleanTitle(stem)
	}
	for i := range result.Episodes {
		if result.Episodes[i].Title == "" {
			result.Episodes[i].Title = cleanTitle(stem)
		}
	}
	return result
}

func episodeNumbers(code string) []int {
	const maxEpisodes = 20
	var episodes []int
	seen := map[int]bool{}
	for _, part := range episodePart.FindAllStringSubmatch(code, -1) {
		end := *number(part[2])
		start := end
		if len(episodes) != 0 && strings.HasPrefix(part[1], "-") {
			start = episodes[len(episodes)-1] + 1
			if end < start || end-start+1 >= maxEpisodes {
				return episodes[:1]
			}
		}
		for n := start; n <= end; n++ {
			if !seen[n] {
				episodes = append(episodes, n)
				seen[n] = true
			}
			if len(episodes) > maxEpisodes {
				return episodes[:1]
			}
		}
	}
	return episodes
}

func cleanTitle(s string) string {
	s = trailingTag.ReplaceAllString(s, "")
	s = strings.ReplaceAll(s, "_", " ")
	if !strings.Contains(s, " ") && strings.Count(s, ".") > 1 {
		s = strings.ReplaceAll(s, ".", " ")
	}
	return strings.Trim(strings.TrimSpace(s), " ._-")
}

func titleYear(s string) (string, *int) {
	s = leadingTag.ReplaceAllString(s, "")
	if m := filmYear.FindStringSubmatch(s); m != nil {
		return cleanTitle(m[1]), number(m[2])
	}
	return cleanTitle(s), nil
}

func number(s string) *int {
	n, err := strconv.Atoi(s)
	if err != nil {
		return nil
	}
	return &n
}
