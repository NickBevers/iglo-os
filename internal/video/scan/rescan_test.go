package scan_test

import (
	"fmt"
	"testing"

	"iglo/internal/video"
)

func BenchmarkNoChangeRescan20k(b *testing.B) {
	f := libraryFixture(b, video.Movies, 0)
	for i := range 20_000 {
		f.put(fmt.Sprintf("Film %05d (2000).mkv", i), "x")
	}
	f.run()
	for b.Loop() {
		result := f.run()
		if result.Files != 20_000 || result.Probed != 0 {
			b.Fatalf("no-change rescan %+v", result)
		}
	}
}
