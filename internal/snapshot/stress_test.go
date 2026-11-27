//go:build stress

package snapshot

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func TestStressLargeGitRepo(t *testing.T) {
	repo := t.TempDir()
	ctx := context.Background()

	mustGit(t, repo, "init", "-b", "main")
	mustGit(t, repo, "config", "user.email", "stress@example.com")
	mustGit(t, repo, "config", "user.name", "Stress")

	// 1. Seed 3,000 tracked files across 60 directories.
	const totalFiles = 3000
	const totalDirs = 60
	for d := range totalDirs {
		if err := os.MkdirAll(filepath.Join(repo, fmt.Sprintf("pkg/mod_%02d", d)), 0o755); err != nil {
			t.Fatalf("mkdir mod_%02d: %v", d, err)
		}
	}
	for i := range totalFiles {
		rel := filepath.Join(fmt.Sprintf("pkg/mod_%02d", i%totalDirs), fmt.Sprintf("file_%04d.go", i))
		content := fmt.Sprintf("package mod%02d\n\nfunc Fn%04d(x int) int {\n\treturn x + %d\n}\n", i%totalDirs, i, i)
		if err := os.WriteFile(filepath.Join(repo, rel), []byte(content), 0o644); err != nil {
			t.Fatalf("write seed %s: %v", rel, err)
		}
	}
	mustGit(t, repo, "add", ".")
	mustGit(t, repo, "commit", "-m", "seed 3000 files")

	// Create a branch for ComputeBranchDiff measurement.
	mustGit(t, repo, "checkout", "-b", "feat/stress")
	branchFile := filepath.Join(repo, "pkg/mod_00/file_0000.go")
	if err := os.WriteFile(branchFile, []byte("package mod00\n\nfunc Fn0000(x int) int {\n\treturn x + 999\n}\n"), 0o644); err != nil {
		t.Fatalf("write branch commit file: %v", err)
	}
	mustGit(t, repo, "add", "pkg/mod_00/file_0000.go")
	mustGit(t, repo, "commit", "-m", "branch delta")

	// Snapshot real .git/index before stress operations.
	indexBefore, err := os.ReadFile(filepath.Join(repo, ".git", "index"))
	if err != nil {
		t.Fatalf("read .git/index: %v", err)
	}

	// 2. Dirty the worktree: 100 modified tracked files, 50 untracked files, 1 large 15,000-line modified file.
	for i := 1; i <= 100; i++ {
		rel := filepath.Join(fmt.Sprintf("pkg/mod_%02d", i%totalDirs), fmt.Sprintf("file_%04d.go", i))
		updated := fmt.Sprintf("package mod%02d\n\nfunc Fn%04d(x int) int {\n\t// modified\n\treturn x*2 + %d\n}\n", i%totalDirs, i, i)
		if err := os.WriteFile(filepath.Join(repo, rel), []byte(updated), 0o644); err != nil {
			t.Fatalf("modify %s: %v", rel, err)
		}
	}
	for i := range 50 {
		rel := filepath.Join(fmt.Sprintf("pkg/mod_%02d", i%totalDirs), fmt.Sprintf("untracked_%02d.go", i))
		body := fmt.Sprintf("package mod%02d\n\nfunc Untracked%02d() string { return \"ok\" }\n", i%totalDirs, i)
		if err := os.WriteFile(filepath.Join(repo, rel), []byte(body), 0o644); err != nil {
			t.Fatalf("write untracked %s: %v", rel, err)
		}
	}
	var bigBuf strings.Builder
	bigBuf.WriteString("package mod01\n\n")
	for l := range 15000 {
		fmt.Fprintf(&bigBuf, "func BigFn_%05d(v int) int { return v + %d }\n", l, l)
	}
	bigRel := "pkg/mod_01/file_0001.go"
	if err := os.WriteFile(filepath.Join(repo, bigRel), []byte(bigBuf.String()), 0o644); err != nil {
		t.Fatalf("write big file: %v", err)
	}

	// 3. Measure ComputeFingerprint (3 iterations).
	var fpTotal time.Duration
	var fp string
	for range 3 {
		t0 := time.Now()
		fp = ComputeFingerprint(ctx, repo)
		fpTotal += time.Since(t0)
	}
	if fp == "" {
		t.Fatal("expected non-empty ComputeFingerprint")
	}

	// 4. Measure ComputeDiff(ScopeUncommitted).
	var msBefore, msAfter runtime.MemStats
	runtime.GC()
	runtime.ReadMemStats(&msBefore)
	tDiff0 := time.Now()
	summary, err := ComputeDiff(ctx, repo, ScopeUncommitted)
	diffDur := time.Since(tDiff0)
	runtime.ReadMemStats(&msAfter)
	if err != nil {
		t.Fatalf("ComputeDiff(ScopeUncommitted) failed: %v", err)
	}
	if summary.TotalFiles != 150 {
		t.Fatalf("expected 150 changed+untracked files, got %d", summary.TotalFiles)
	}
	if len(summary.AllFiles) != 3050 {
		t.Fatalf("expected 3050 total AllFiles, got %d", len(summary.AllFiles))
	}

	// 5. Measure CaptureTree (temp GIT_INDEX_FILE).
	tCap0 := time.Now()
	treeHash, err := CaptureTree(ctx, repo)
	capDur := time.Since(tCap0)
	if err != nil || strings.TrimSpace(treeHash) == "" {
		t.Fatalf("CaptureTree failed: hash=%q err=%v", treeHash, err)
	}

	// 6. Measure ComputeBranchDiff.
	tBranch0 := time.Now()
	branchSummary, err := ComputeBranchDiff(ctx, repo, "main")
	branchDur := time.Since(tBranch0)
	if err != nil {
		t.Fatalf("ComputeBranchDiff failed: %v", err)
	}
	if branchSummary.TotalFiles < 151 {
		t.Fatalf("expected >= 151 branch diff files, got %d", branchSummary.TotalFiles)
	}

	// Verify real .git/index was never modified.
	indexAfter, err := os.ReadFile(filepath.Join(repo, ".git", "index"))
	if err != nil {
		t.Fatalf("read .git/index after: %v", err)
	}
	if !bytes.Equal(indexBefore, indexAfter) {
		t.Fatal("stress operations mutated real .git/index")
	}

	var allocDeltaKB uint64
	if msAfter.TotalAlloc >= msBefore.TotalAlloc {
		allocDeltaKB = (msAfter.TotalAlloc - msBefore.TotalAlloc) / 1024
	}
	t.Logf("STRESS_REPO tracked=3000 dirty=150 (1x15k-line): fingerprint_avg=%s compute_diff=%s capture_tree=%s compute_branch=%s diff_total_alloc=%dKiB",
		fpTotal/3, diffDur, capDur, branchDur, allocDeltaKB)
}
