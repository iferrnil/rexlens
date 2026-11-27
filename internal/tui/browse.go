package tui

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"strconv"
	"strings"
)

// SearchHit represents a single full-repo grep match.
type SearchHit struct {
	Path string
	Line int
	Text string
}

// searchRepo runs a fast streaming full-repository text search using ripgrep (rg),
// falling back to `git grep` if rg is not installed.
func searchRepo(ctx context.Context, repoDir, query string) ([]SearchHit, error) {
	q := strings.TrimSpace(query)
	if q == "" {
		return []SearchHit{}, nil
	}

	const maxHits = 150
	if rgPath, lookErr := exec.LookPath("rg"); lookErr == nil {
		hits, code, err := streamSearchCmd(ctx, repoDir, maxHits, rgPath,
			"--no-heading",
			"--line-number",
			"--color=never",
			"--smart-case",
			"--fixed-strings",
			"--max-count=10",
			"--max-filesize=2M",
			"--",
			q,
			".",
		)
		if err != nil && code == 1 && len(hits) == 0 {
			return []SearchHit{}, nil
		}
		if err != nil && len(hits) == 0 {
			return nil, fmt.Errorf("searching repository: %w", err)
		}
		return hits, nil
	}

	hits, code, err := streamSearchCmd(ctx, repoDir, maxHits, "git",
		"-C", repoDir,
		"grep",
		"-n", "-I", "-F", "-i",
		"-e", q,
		"--",
	)
	if err == nil || code == 1 {
		return hits, nil
	}

	// Only fall back to --no-index when git grep failed (not a git repo), never on exit 1 (no matches).
	hits, code, err = streamSearchCmd(ctx, repoDir, maxHits, "git",
		"-C", repoDir,
		"grep",
		"--no-index",
		"-n", "-I", "-F", "-i",
		"-e", q,
		"--",
		".",
	)
	if err != nil && (code == 1 || len(hits) == 0) {
		if code == 1 {
			return []SearchHit{}, nil
		}
		return nil, fmt.Errorf("searching repository: %w", err)
	}
	return hits, nil
}

func streamSearchCmd(ctx context.Context, dir string, maxHits int, bin string, args ...string) ([]SearchHit, int, error) {
	cmdCtx, cancel := context.WithCancel(ctx)
	defer cancel()

	cmd := exec.CommandContext(cmdCtx, bin, args...)
	cmd.Dir = dir
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, -1, err
	}
	if err := cmd.Start(); err != nil {
		return nil, -1, err
	}

	hits := []SearchHit{}
	reader := bufio.NewReaderSize(stdout, 64*1024)
	capped := false
	for {
		line, readErr := reader.ReadString('\n')
		line = strings.TrimRight(line, "\r\n")
		if line != "" {
			if hit, ok := parseSearchHitLine(line); ok {
				hits = append(hits, hit)
				if len(hits) >= maxHits {
					capped = true
					cancel()
					break
				}
			}
		}
		if readErr != nil {
			if errors.Is(readErr, io.EOF) {
				break
			}
			break
		}
	}

	_ = stdout.Close()
	waitErr := cmd.Wait()
	if capped {
		return hits, 0, nil
	}
	exitCode := 0
	if waitErr != nil {
		var exitErr *exec.ExitError
		if errors.As(waitErr, &exitErr) {
			exitCode = exitErr.ExitCode()
		} else {
			exitCode = -1
		}
	}
	return hits, exitCode, waitErr
}

func parseSearchHitLine(line string) (SearchHit, bool) {
	firstColon := strings.IndexByte(line, ':')
	if firstColon <= 0 {
		return SearchHit{}, false
	}
	rest := line[firstColon+1:]
	secondColon := strings.IndexByte(rest, ':')
	if secondColon <= 0 {
		return SearchHit{}, false
	}
	lineNo, convErr := strconv.Atoi(rest[:secondColon])
	if convErr != nil {
		return SearchHit{}, false
	}
	return SearchHit{
		Path: strings.TrimPrefix(line[:firstColon], "./"),
		Line: lineNo,
		Text: strings.TrimSpace(rest[secondColon+1:]),
	}, true
}
