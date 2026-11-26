package tui

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
)

// SymbolItem represents a function, method, type, or class in the current file.
type SymbolItem struct {
	Kind string // "func", "type", "class", etc.
	Name string
	Line int // 1-based line number
}

// SearchHit represents a single full-repo grep match.
type SearchHit struct {
	Path string
	Line int
	Text string
}

var genericSymbolPatterns = []*regexp.Regexp{
	regexp.MustCompile(`^\s*(?:export\s+)?(?:async\s+)?(?:local\s+)?function\s+([A-Za-z_$][\w$.:]*)`),
	regexp.MustCompile(`^\s*(?:export\s+)?(?:default\s+)?(?:abstract\s+)?class\s+([A-Za-z_$][\w$]*)`),
	regexp.MustCompile(`^\s*(?:export\s+)?(?:interface|type|enum)\s+([A-Za-z_$][\w$]*)`),
	regexp.MustCompile(`^\s*(?:async\s+)?def\s+([A-Za-z_]\w*)`),
	regexp.MustCompile(`^\s*(?:pub(?:\([^)]*\))?\s+)?(?:async\s+)?fn\s+([A-Za-z_]\w*)`),
	regexp.MustCompile(`^\s*(?:pub(?:\([^)]*\))?\s+)?(?:struct|enum|trait|impl)\s+([A-Za-z_]\w*)`),
}

// extractSymbols extracts functions/types/classes from file lines.
// Uses stdlib go/parser for .go files and lightweight regexes for other languages.
func extractSymbols(relPath string, lines []string) []SymbolItem {
	if len(lines) == 0 {
		return []SymbolItem{}
	}
	if strings.EqualFold(filepath.Ext(relPath), ".go") {
		if syms := extractGoSymbols(strings.Join(lines, "\n")); len(syms) > 0 {
			return syms
		}
	}
	ext := strings.ToLower(filepath.Ext(relPath))
	if ext == ".md" || ext == ".markdown" {
		return extractMarkdownHeadings(lines)
	}

	out := []SymbolItem{}
	for i, line := range lines {
		for _, re := range genericSymbolPatterns {
			if m := re.FindStringSubmatch(line); len(m) >= 2 {
				kind := "sym"
				trimmed := strings.TrimSpace(line)
				switch {
				case strings.Contains(trimmed, "class "):
					kind = "class"
				case strings.Contains(trimmed, "interface "), strings.Contains(trimmed, "trait "):
					kind = "iface"
				case strings.Contains(trimmed, "struct "), strings.Contains(trimmed, "type "), strings.Contains(trimmed, "enum "):
					kind = "type"
				default:
					kind = "func"
				}
				out = append(out, SymbolItem{
					Kind: kind,
					Name: m[1],
					Line: i + 1,
				})
				break
			}
		}
	}
	return out
}

func extractMarkdownHeadings(lines []string) []SymbolItem {
	out := []SymbolItem{}
	inFence := false
	for i, raw := range lines {
		trimmed := strings.TrimSpace(raw)
		if strings.HasPrefix(trimmed, "```") {
			inFence = !inFence
			continue
		}
		if inFence || !strings.HasPrefix(trimmed, "#") {
			continue
		}
		level := 0
		for level < len(trimmed) && level < 6 && trimmed[level] == '#' {
			level++
		}
		if level == 0 || level >= len(trimmed) || (trimmed[level] != ' ' && trimmed[level] != '\t') {
			continue
		}
		title := strings.TrimSpace(trimmed[level:])
		title = strings.TrimRight(title, "# ")
		if title == "" {
			continue
		}
		out = append(out, SymbolItem{
			Kind: fmt.Sprintf("h%d", level),
			Name: title,
			Line: i + 1,
		})
	}
	return out
}

func extractGoSymbols(src string) []SymbolItem {
	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, "", src, 0)
	if err != nil && file == nil {
		return nil
	}

	out := []SymbolItem{}
	for _, decl := range file.Decls {
		switch d := decl.(type) {
		case *ast.FuncDecl:
			name := d.Name.Name
			if d.Recv != nil && len(d.Recv.List) > 0 {
				name = formatRecvType(d.Recv.List[0].Type) + "." + name
			}
			out = append(out, SymbolItem{
				Kind: "func",
				Name: name,
				Line: fset.Position(d.Pos()).Line,
			})
		case *ast.GenDecl:
			if d.Tok != token.TYPE {
				continue
			}
			for _, spec := range d.Specs {
				ts, ok := spec.(*ast.TypeSpec)
				if !ok {
					continue
				}
				out = append(out, SymbolItem{
					Kind: "type",
					Name: ts.Name.Name,
					Line: fset.Position(ts.Pos()).Line,
				})
			}
		}
	}
	return out
}

func formatRecvType(expr ast.Expr) string {
	switch t := expr.(type) {
	case *ast.StarExpr:
		return "*" + formatRecvType(t.X)
	case *ast.Ident:
		return t.Name
	case *ast.IndexExpr:
		return formatRecvType(t.X)
	case *ast.IndexListExpr:
		return formatRecvType(t.X)
	default:
		return ""
	}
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
