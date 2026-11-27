package snapshot

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/lang/rexlens/internal/fsatomic"
)

// emptyTreeHash is Git's well-known SHA-1 for an empty tree object.
const emptyTreeHash = "4b825dc642cb6eb9a060e54bf8d69288fbee4904"

type repoContext struct {
	root     string
	gitDir   string
	stateDir string
}

func resolveRepoContext(ctx context.Context, dir string) repoContext {
	if dir == "" {
		dir = "."
	}
	root := dir
	gitDir := ""
	out, err := runGit(ctx, dir, nil, "rev-parse", "--show-toplevel", "--absolute-git-dir")
	if err == nil {
		lines := strings.Split(strings.TrimSpace(out), "\n")
		if len(lines) >= 1 && strings.TrimSpace(lines[0]) != "" {
			root = strings.TrimSpace(lines[0])
		}
		if len(lines) >= 2 && strings.TrimSpace(lines[1]) != "" {
			gitDir = strings.TrimSpace(lines[1])
		}
	}
	if gitDir == "" {
		gitDir = filepath.Join(root, ".git")
	}
	return repoContext{
		root:     root,
		gitDir:   gitDir,
		stateDir: filepath.Join(gitDir, "rexlens"),
	}
}

// ResolveRepoRoot returns the top-level directory of the Git repository containing dir.
// If git resolution fails, it returns dir unchanged.
func ResolveRepoRoot(ctx context.Context, dir string) string {
	return resolveRepoContext(ctx, dir).root
}

// GitDir returns the absolute Git directory path for repoDir, supporting worktrees
// and subdirectories. Falls back to <repoDir>/.git if git resolution fails.
func GitDir(ctx context.Context, repoDir string) string {
	return resolveRepoContext(ctx, repoDir).gitDir
}

// StateDir returns <git-dir>/rexlens for repoDir, properly isolating Git worktrees
// (where .git is a file pointing to .git/worktrees/<name>) and nested subdirectories.
func StateDir(ctx context.Context, repoDir string) string {
	return resolveRepoContext(ctx, repoDir).stateDir
}

// HeadHash returns the resolved commit hash for HEAD, or "" on an unborn branch.
func HeadHash(ctx context.Context, repoDir string) string {
	out, err := runGit(ctx, repoDir, nil, "rev-parse", "--verify", "HEAD")
	if err != nil {
		return ""
	}
	return strings.TrimSpace(out)
}

// ComputeFingerprint returns a fast, lightweight digest of HEAD + working-tree status +
// size/mtime of every dirty file + rexlens state files (turns/comments) so editing an
// already-modified file immediately invalidates the fingerprint while idle repos stay cheap.
func ComputeFingerprint(ctx context.Context, repoDir string) string {
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()

	rc := resolveRepoContext(ctx, repoDir)
	head, _ := runGit(ctx, rc.root, nil, "rev-parse", "--verify", "HEAD")
	statusBytes, stErr := runGitBytes(ctx, rc.root, nil, "status", "--porcelain=v1", "-z", "-uall")
	if stErr != nil || ctx.Err() != nil {
		return ""
	}

	var meta strings.Builder
	meta.WriteString(strings.TrimSpace(head))
	meta.WriteByte('|')
	meta.Write(statusBytes)

	// Stat every dirty/untracked path so subsequent edits to an already-modified file change the fingerprint.
	entries := bytes.Split(statusBytes, []byte{0})
	for i := 0; i < len(entries); i++ {
		entry := entries[i]
		if len(entry) < 4 {
			continue
		}
		x := entry[0]
		y := entry[1]
		rel := string(entry[3:])
		// Under -z, renames and copies emit "XY new\0old\0"; skip the secondary old path entry.
		if x == 'R' || x == 'C' || y == 'R' || y == 'C' {
			i++
		}
		local := filepath.FromSlash(rel)
		if !filepath.IsLocal(local) {
			continue
		}
		if info, err := os.Lstat(filepath.Join(rc.root, local)); err == nil {
			fmt.Fprintf(&meta, "|%s:%d:%d", rel, info.Size(), info.ModTime().UnixNano())
		}
	}

	for _, name := range []string{"turns.json", "comments.json"} {
		if info, err := os.Stat(filepath.Join(rc.stateDir, name)); err == nil {
			fmt.Fprintf(&meta, "|%s:%d:%d", name, info.Size(), info.ModTime().UnixNano())
		}
	}
	return fsatomic.HashBytes([]byte(meta.String()))
}

// ListBranchRefs returns local and remote branch refs in repoDir (excluding HEAD and the
// current branch), with common default branches promoted to the front.
func ListBranchRefs(ctx context.Context, repoDir string) ([]string, error) {
	root := ResolveRepoRoot(ctx, repoDir)
	curBranch := ""
	if out, err := runGit(ctx, root, nil, "rev-parse", "--abbrev-ref", "HEAD"); err == nil {
		curBranch = strings.TrimSpace(out)
	}

	out, err := runGit(
		ctx,
		root,
		nil,
		"for-each-ref",
		"--sort=-committerdate",
		"--count=100",
		"--format=%(refname:short)",
		"refs/heads",
		"refs/remotes",
	)
	if err != nil {
		return []string{}, err
	}

	seen := make(map[string]bool)
	raw := make([]string, 0, 32)
	for _, line := range strings.Split(out, "\n") {
		ref := strings.TrimSpace(line)
		if ref == "" || ref == "HEAD" || strings.HasSuffix(ref, "/HEAD") || ref == curBranch || seen[ref] {
			continue
		}
		seen[ref] = true
		raw = append(raw, ref)
	}

	// Promote common default base branches so users find them immediately.
	preferred := []string{"main", "master", "develop", "origin/main", "origin/master", "origin/develop"}
	ordered := make([]string, 0, len(raw))
	used := make(map[string]bool, len(raw))
	for _, pref := range preferred {
		if seen[pref] {
			ordered = append(ordered, pref)
			used[pref] = true
		}
	}
	for _, ref := range raw {
		if !used[ref] {
			ordered = append(ordered, ref)
		}
	}
	return ordered, nil
}

func resolveHeadOrEmpty(ctx context.Context, repoDir string) string {
	out, err := runGit(ctx, repoDir, nil, "rev-parse", "--verify", "HEAD^{tree}")
	if err != nil {
		return emptyTreeHash
	}
	return strings.TrimSpace(out)
}

func resolveBranchBase(ctx context.Context, repoDir string) (string, string) {
	curBranch := "HEAD"
	if out, err := runGit(ctx, repoDir, nil, "rev-parse", "--abbrev-ref", "HEAD"); err == nil {
		if trimmed := strings.TrimSpace(out); trimmed != "" {
			curBranch = trimmed
		}
	}

	defaultRemoteRef := ""
	defShort := ""
	if sym, err := runGit(ctx, repoDir, nil, "symbolic-ref", "--short", "refs/remotes/origin/HEAD"); err == nil {
		if def := strings.TrimSpace(sym); def != "" {
			defaultRemoteRef = def
			if _, after, ok := strings.Cut(def, "/"); ok {
				defShort = after
			} else {
				defShort = def
			}
		}
	}

	upstreamRef := ""
	if out, err := runGit(ctx, repoDir, nil, "rev-parse", "--abbrev-ref", "--symbolic-full-name", "@{upstream}"); err == nil {
		upstreamRef = strings.TrimSpace(out)
	}

	isBaseBranch := curBranch == "main" || curBranch == "master" || (defShort != "" && curBranch == defShort)
	var rawCandidates []string
	if isBaseBranch {
		originCur := ""
		if curBranch != "HEAD" {
			originCur = "origin/" + curBranch
		}
		rawCandidates = []string{upstreamRef, defaultRemoteRef, originCur, "origin/main", "origin/master"}
	} else {
		rawCandidates = []string{defShort, "main", "master", defaultRemoteRef, "origin/main", "origin/master", upstreamRef}
	}

	seen := make(map[string]bool, len(rawCandidates))
	candidates := make([]string, 0, len(rawCandidates))
	for _, c := range rawCandidates {
		if c == "" || c == "HEAD" || c == curBranch || seen[c] {
			continue
		}
		seen[c] = true
		candidates = append(candidates, c)
	}

	baseRef := ""
	baseName := ""
	for _, candidate := range candidates {
		if err := validateGitRef(candidate); err != nil {
			continue
		}
		out, err := runGit(ctx, repoDir, nil, "merge-base", "--end-of-options", "HEAD", candidate)
		if err == nil {
			if base := strings.TrimSpace(out); base != "" {
				baseRef = base
				baseName = candidate
				break
			}
		}
	}
	if baseRef == "" {
		baseRef = resolveHeadOrEmpty(ctx, repoDir)
		baseName = "HEAD"
	}

	ahead := 0
	if baseRef != emptyTreeHash && baseName != "HEAD" {
		if cntOut, err := runGit(ctx, repoDir, nil, "rev-list", "--count", baseRef+"..HEAD"); err == nil {
			if n, convErr := strconv.Atoi(strings.TrimSpace(cntOut)); convErr == nil && n >= 0 {
				ahead = n
			}
		}
	}

	return baseRef, formatBranchLabel(curBranch, baseName, ahead)
}

func resolveCommitRef(ctx context.Context, repoDir, ref string) (string, error) {
	if err := validateGitRef(ref); err != nil {
		return "", err
	}
	out, err := runGit(ctx, repoDir, nil, "rev-parse", "--verify", "--end-of-options", ref+"^{commit}")
	if err != nil {
		return "", fmt.Errorf("resolving git ref %q: %w", ref, err)
	}
	resolved := strings.TrimSpace(out)
	if resolved == "" {
		return "", fmt.Errorf("empty commit hash for ref %q", ref)
	}
	return resolved, nil
}

func resolveExplicitBranchBase(ctx context.Context, repoDir, baseName string) (string, string, error) {
	resolvedCommit, err := resolveCommitRef(ctx, repoDir, baseName)
	if err != nil {
		return "", "", err
	}

	curBranch := "HEAD"
	if out, brErr := runGit(ctx, repoDir, nil, "rev-parse", "--abbrev-ref", "HEAD"); brErr == nil {
		if trimmed := strings.TrimSpace(out); trimmed != "" {
			curBranch = trimmed
		}
	}

	baseRef := resolvedCommit
	if mbOut, mbErr := runGit(ctx, repoDir, nil, "merge-base", "--end-of-options", "HEAD", baseName); mbErr == nil {
		if mb := strings.TrimSpace(mbOut); mb != "" {
			baseRef = mb
		}
	}

	ahead := 0
	if cntOut, cntErr := runGit(ctx, repoDir, nil, "rev-list", "--count", baseRef+"..HEAD"); cntErr == nil {
		if n, convErr := strconv.Atoi(strings.TrimSpace(cntOut)); convErr == nil && n >= 0 {
			ahead = n
		}
	}

	return baseRef, formatBranchLabel(curBranch, baseName, ahead), nil
}

func formatBranchLabel(curBranch, baseName string, ahead int) string {
	switch {
	case ahead == 0 && (curBranch == baseName || baseName == "HEAD"):
		return fmt.Sprintf("On %s (0 branch commits — same as All Changes)", curBranch)
	case ahead == 0:
		return fmt.Sprintf("%s → %s (0 commits ahead)", curBranch, baseName)
	case ahead == 1:
		return fmt.Sprintf("%s → %s (1 commit)", curBranch, baseName)
	default:
		return fmt.Sprintf("%s → %s (%d commits)", curBranch, baseName, ahead)
	}
}

func gitCommandEnv(env []string) []string {
	var base []string
	if env != nil {
		base = make([]string, len(env), len(env)+1)
		copy(base, env)
	} else {
		sysEnv := os.Environ()
		base = make([]string, len(sysEnv), len(sysEnv)+1)
		copy(base, sysEnv)
	}
	return append(base, "GIT_OPTIONAL_LOCKS=0")
}

func gitTreeExists(ctx context.Context, repoDir, ref string) bool {
	if ref == "" || validateGitRef(ref) != nil {
		return false
	}
	if ref == emptyTreeHash {
		return true
	}
	_, err := runGit(ctx, repoDir, nil, "cat-file", "-e", "--end-of-options", ref+"^{tree}")
	return err == nil
}

func runGitBytesLimited(ctx context.Context, repoDir string, env []string, limitBytes int64, args ...string) ([]byte, bool, error) {
	cmdCtx, cancel := context.WithCancel(ctx)
	defer cancel()

	fullArgs := make([]string, 0, len(args)+2)
	fullArgs = append(fullArgs, "-C", repoDir)
	fullArgs = append(fullArgs, args...)

	cmd := exec.CommandContext(cmdCtx, "git", fullArgs...)
	cmd.Env = gitCommandEnv(env)

	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, false, err
	}
	var stderr bytes.Buffer
	cmd.Stderr = &stderr

	if err := cmd.Start(); err != nil {
		return nil, false, err
	}
	data, readErr := io.ReadAll(io.LimitReader(stdout, limitBytes+1))
	_ = stdout.Close()
	if int64(len(data)) > limitBytes {
		cancel()
		_ = cmd.Wait()
		return nil, true, nil
	}
	waitErr := cmd.Wait()
	if readErr != nil {
		return nil, false, readErr
	}
	if waitErr != nil {
		return nil, false, fmt.Errorf("git %s (%s): %w", strings.Join(args, " "), strings.TrimSpace(stderr.String()), waitErr)
	}
	return data, false, nil
}

func runGitBytes(ctx context.Context, repoDir string, env []string, args ...string) ([]byte, error) {
	fullArgs := make([]string, 0, len(args)+2)
	fullArgs = append(fullArgs, "-C", repoDir)
	fullArgs = append(fullArgs, args...)

	cmd := exec.CommandContext(ctx, "git", fullArgs...)
	cmd.Env = gitCommandEnv(env)

	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr

	if err := cmd.Run(); err != nil {
		return nil, fmt.Errorf("git %s (%s): %w", strings.Join(args, " "), strings.TrimSpace(stderr.String()), err)
	}
	return stdout.Bytes(), nil
}

func runGit(ctx context.Context, repoDir string, env []string, args ...string) (string, error) {
	out, err := runGitBytes(ctx, repoDir, env, args...)
	if err != nil {
		return "", err
	}
	return string(out), nil
}
