package snapshot

import (
	"fmt"
	"strings"
	"testing"
)

func buildBenchmarkDiff(fileCount, hunksPerFile int) string {
	var b strings.Builder
	b.Grow(fileCount * hunksPerFile * 480)
	for f := range fileCount {
		path := fmt.Sprintf("pkg/mod%02d/file_%04d.go", f%25, f)
		fmt.Fprintf(&b, "diff --git a/%s b/%s\n", path, path)
		fmt.Fprintf(&b, "index 1111111..2222222 100644\n")
		fmt.Fprintf(&b, "--- a/%s\n+++ b/%s\n", path, path)
		for h := range hunksPerFile {
			base := h*20 + 1
			fmt.Fprintf(&b, "@@ -%d,6 +%d,6 @@ func handler%d(ctx context.Context) error {\n", base, base, h)
			fmt.Fprintf(&b, " \tif ctx == nil { return ErrMissingContext }\n")
			fmt.Fprintf(&b, "-	result := processLegacyRecord(ctx, \"item_%d\", oldConfigTimeout)\n", h)
			fmt.Fprintf(&b, "-	metrics.Count(\"legacy.hit\", 1, \"env:prod\")\n")
			fmt.Fprintf(&b, "+	result := processModernRecord(ctx, \"item_%d\", newConfigTimeout, true)\n", h)
			fmt.Fprintf(&b, "+	metrics.Count(\"modern.hit\", 1, \"env:prod\")\n")
			fmt.Fprintf(&b, " \treturn result.Validate()\n")
			fmt.Fprintf(&b, " }\n")
		}
	}
	return b.String()
}

func BenchmarkParseUnifiedDiffReader(b *testing.B) {
	for _, fileCount := range []int{10, 100, 500} {
		raw := buildBenchmarkDiff(fileCount, 4)
		b.Run(fmt.Sprintf("files=%d", fileCount), func(b *testing.B) {
			b.ReportAllocs()
			b.SetBytes(int64(len(raw)))
			var parsed []FileChange
			var err error
			for b.Loop() {
				parsed, err = ParseUnifiedDiffReader(strings.NewReader(raw))
				if err != nil {
					b.Fatal(err)
				}
			}
			if len(parsed) != fileCount {
				b.Fatalf("expected %d parsed files, got %d", fileCount, len(parsed))
			}
		})
	}
}

func BenchmarkComputeWordDiff(b *testing.B) {
	cases := []struct {
		name string
		old  string
		new  string
	}{
		{
			name: "short_80",
			old:  `	val, err := store.FetchUserByID(ctx, req.UserID, withTimeout(5*time.Second))`,
			new:  `	val, err := store.FetchAccountByUUID(ctx, req.AccountID, withTimeout(10*time.Second))`,
		},
		{
			name: "long_400",
			old:  strings.Repeat(`processLegacyToken(ctx, alphaBeta, 12345, "v1") + `, 8) + `tailLegacy`,
			new:  strings.Repeat(`processModernToken(ctx, gammaDelta, 67890, "v2") + `, 8) + `tailModern`,
		},
		{
			name: "high_token_fallback_300",
			old:  strings.Repeat("a,", 160) + "endOld",
			new:  strings.Repeat("b,", 160) + "endNew",
		},
	}

	for _, tc := range cases {
		b.Run(tc.name, func(b *testing.B) {
			b.ReportAllocs()
			var o, n []WordSpan
			for b.Loop() {
				o, n = computeWordDiff(tc.old, tc.new)
			}
			_, _ = o, n
		})
	}
}

func BenchmarkClassifyFileRisk(b *testing.B) {
	files := make([]FileChange, 500)
	for i := range files {
		var path string
		status := "M"
		text := `	return computeValue(ctx, cfg)`
		switch i % 5 {
		case 0:
			path = fmt.Sprintf("internal/svc/service_%d.go", i)
		case 1:
			path = fmt.Sprintf(".github/workflows/ci_%d.yml", i)
		case 2:
			path = fmt.Sprintf("internal/svc/service_%d_test.go", i)
			status = "D"
		case 3:
			path = "go.sum"
		case 4:
			path = fmt.Sprintf("internal/auth/config_%d.go", i)
			text = `	const apiKey = "sk_test_placeholder"`
		}
		files[i] = FileChange{
			Path:   path,
			Status: status,
			Kind:   KindFile,
			Hunks: []Hunk{{
				Header: "@@ -1,1 +1,1 @@",
				Lines:  []DiffLine{{Kind: LineAdd, NewLine: 1, Text: text}},
			}},
		}
	}

	b.ReportAllocs()
	for b.Loop() {
		high := 0
		for _, fc := range files {
			if ClassifyFileRisk(fc).IsHighSignal() {
				high++
			}
		}
		if high == 0 {
			b.Fatal("expected risk hits")
		}
	}
}
