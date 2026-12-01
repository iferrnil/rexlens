package tui

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"os/exec"
	"strconv"
	"strings"
	"unicode/utf8"
)

const (
	maxSearchLineBytes    = 8 * 1024
	maxSearchHitTextRunes = 512
)

// SearchHit represents a single full-repo grep match.
type SearchHit struct {
	Path string
	Line int
	Text string
}

// searchRepo runs a fast streaming full-repository text search using ripgrep (rg),
// falling back to `git grep` if rg is not installed.
func searchRepo(ctx context.Context, repoDir, query string) ([]SearchHit, bool, error) {
	q := strings.TrimSpace(query)
	if q == "" {
		return []SearchHit{}, false, nil
	}

	const maxHits = 150
	const perFileMax = 10
	if rgPath, lookErr := exec.LookPath("rg"); lookErr == nil {
		hits, truncated, code, err := streamSearchCmd(ctx, repoDir, maxHits, perFileMax, rgPath,
			"--null",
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
			return []SearchHit{}, false, nil
		}
		if err != nil && len(hits) == 0 {
			return nil, false, fmt.Errorf("searching repository: %w", err)
		}
		return hits, truncated, nil
	}

	hits, truncated, code, err := streamSearchCmd(ctx, repoDir, maxHits, perFileMax, "git",
		"-C", repoDir,
		"grep",
		"-n", "-z", "-I", "-F", "-i",
		"-e", q,
		"--",
	)
	if err == nil || code == 1 {
		return hits, truncated, nil
	}

	// Only fall back to --no-index when git grep failed (not a git repo), never on exit 1 (no matches).
	hits, truncated, code, err = streamSearchCmd(ctx, repoDir, maxHits, perFileMax, "git",
		"-C", repoDir,
		"grep",
		"--no-index",
		"-n", "-z", "-I", "-F", "-i",
		"-e", q,
		"--",
		".",
	)
	if err != nil && (code == 1 || len(hits) == 0) {
		if code == 1 {
			return []SearchHit{}, false, nil
		}
		return nil, false, fmt.Errorf("searching repository: %w", err)
	}
	return hits, truncated, nil
}

func streamSearchCmd(ctx context.Context, dir string, maxHits, perFileMax int, bin string, args ...string) ([]SearchHit, bool, int, error) {
	cmdCtx, cancel := context.WithCancel(ctx)
	defer cancel()

	cmd := exec.CommandContext(cmdCtx, bin, args...)
	cmd.Dir = dir
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, false, -1, err
	}
	if err := cmd.Start(); err != nil {
		return nil, false, -1, err
	}

	hits := []SearchHit{}
	perFile := map[string]int{}
	reader := bufio.NewReaderSize(stdout, 64*1024)
	truncated := false
	for {
		line, readErr := readBoundedSearchLine(reader, maxSearchLineBytes)
		line = strings.TrimRight(line, "\r\n")
		if line != "" {
			if hit, ok := parseSearchHitLine(line); ok {
				if perFileMax > 0 && perFile[hit.Path] >= perFileMax {
					// Cap matches per file so a dense file does not exhaust maxHits.
					if readErr != nil {
						break
					}
					continue
				}
				if len(hits) >= maxHits {
					truncated = true
					cancel()
					break
				}
				perFile[hit.Path]++
				hits = append(hits, hit)
			}
		}
		if readErr != nil {
			break
		}
	}

	_ = stdout.Close()
	waitErr := cmd.Wait()
	if truncated {
		return hits, true, 0, nil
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
	return hits, false, exitCode, waitErr
}

func readBoundedSearchLine(r *bufio.Reader, maxBytes int) (string, error) {
	var buf []byte
	overflowed := false
	for {
		frag, err := r.ReadSlice('\n')
		if !overflowed && len(frag) > 0 {
			if len(buf)+len(frag) <= maxBytes {
				buf = append(buf, frag...)
			} else {
				rem := maxBytes - len(buf)
				if rem > 0 {
					buf = append(buf, frag[:rem]...)
				}
				overflowed = true
			}
		}
		if !errors.Is(err, bufio.ErrBufferFull) {
			if overflowed {
				// Trim any trailing incomplete UTF-8 sequence created by byte-capping.
				for len(buf) > 0 && !utf8.Valid(buf) && len(buf) > max(0, maxBytes-4) {
					buf = buf[:len(buf)-1]
				}
			}
			return string(buf), err
		}
	}
}

func parseSearchHitLine(line string) (SearchHit, bool) {
	nul := strings.IndexByte(line, 0)
	if nul <= 0 {
		return SearchHit{}, false
	}
	path := strings.TrimPrefix(line[:nul], "./")
	rest := line[nul+1:]
	i := 0
	for i < len(rest) && rest[i] >= '0' && rest[i] <= '9' {
		i++
	}
	if i == 0 || i >= len(rest) || (rest[i] != ':' && rest[i] != 0) {
		return SearchHit{}, false
	}
	lineNo, convErr := strconv.Atoi(rest[:i])
	if convErr != nil {
		return SearchHit{}, false
	}
	return SearchHit{
		Path: path,
		Line: lineNo,
		Text: truncateRunes(strings.TrimSpace(rest[i+1:]), maxSearchHitTextRunes),
	}, true
}
