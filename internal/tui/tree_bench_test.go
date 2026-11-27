package tui

import (
	"fmt"
	"testing"

	"github.com/lang/rexlens/internal/snapshot"
)

func buildTreeBenchFixture(allCount, changedCount int) ([]snapshot.FileChange, []string, map[string]snapshot.FileRisk, map[string]bool) {
	allFiles := make([]string, allCount)
	for i := range allCount {
		allFiles[i] = fmt.Sprintf("internal/mod%02d/sub%02d/component_%04d.go", i%20, (i/20)%10, i)
	}
	files := make([]snapshot.FileChange, changedCount)
	risks := make(map[string]snapshot.FileRisk, changedCount/4)
	reviewed := make(map[string]bool, changedCount/2)
	for i := range changedCount {
		p := allFiles[(i*7)%allCount]
		files[i] = snapshot.FileChange{
			Path:      p,
			Status:    "M",
			Kind:      snapshot.KindFile,
			Additions: (i % 40) + 1,
			Deletions: (i % 15) + 1,
		}
		if i%4 == 0 {
			risks[p] = snapshot.FileRisk{Level: snapshot.RiskConfig, Reasons: []string{"config"}}
		}
		if i%2 == 0 {
			reviewed[p] = true
		}
	}
	return files, allFiles, risks, reviewed
}

func BenchmarkBuildTreeRowsFiltered(b *testing.B) {
	files, all10k, _, reviewed := buildTreeBenchFixture(10000, 300)
	all1k := all10k[:1000]
	dirExp := map[string]bool{}
	hideFn := func(p string) bool { return reviewed[p] }

	cases := []struct {
		name     string
		allFiles []string
		filter   string
		hide     func(string) bool
	}{
		{name: "all=1000_noFilter", allFiles: all1k},
		{name: "all=10000_noFilter", allFiles: all10k},
		{name: "all=10000_filter=mod05", allFiles: all10k, filter: "mod05"},
		{name: "all=10000_hideReviewed", allFiles: all10k, hide: hideFn},
	}

	for _, tc := range cases {
		b.Run(tc.name, func(b *testing.B) {
			b.ReportAllocs()
			var rows []treeRow
			for b.Loop() {
				rows = buildTreeRowsFiltered(files, tc.allFiles, true, dirExp, tc.filter, tc.hide)
			}
			_ = rows
		})
	}
}

func BenchmarkBuildSortedFileRows(b *testing.B) {
	files, _, risks, _ := buildTreeBenchFixture(2000, 500)
	for _, mode := range []TreeSortMode{TreeSortRisk, TreeSortChurn} {
		b.Run("files=500_"+mode.Label(), func(b *testing.B) {
			b.ReportAllocs()
			var rows []treeRow
			for b.Loop() {
				rows = buildSortedFileRows(files, mode, risks, "", nil)
			}
			_ = rows
		})
	}
}
