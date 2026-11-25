package tui

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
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
	default:
		return ""
	}
}

// searchRepo runs a fast full-repository text search using ripgrep (rg),
// falling back to `git grep` if rg is not installed.
func searchRepo(ctx context.Context, repoDir, query string) ([]SearchHit, error) {
	q := strings.TrimSpace(query)
	if q == "" {
		return []SearchHit{}, nil
	}

	const maxHits = 150
	var raw []byte
	var err error

	if rgPath, lookErr := exec.LookPath("rg"); lookErr == nil {
		cmd := exec.CommandContext(
			ctx,
			rgPath,
			"--no-heading",
			"--line-number",
			"--color=never",
			"--smart-case",
			"--fixed-strings",
			"--max-count=10",
			"--max-filesize=2M",
			q,
			".",
		)
		cmd.Dir = repoDir
		var stdout bytes.Buffer
		cmd.Stdout = &stdout
		err = cmd.Run()
		raw = stdout.Bytes()
		// rg exits 1 when there are zero matches (not an error).
		if err != nil && len(raw) == 0 {
			var exitErr *exec.ExitError
			if ok := isExitCode1(err, &exitErr); ok {
				return []SearchHit{}, nil
			}
		}
	} else {
		cmd := exec.CommandContext(
			ctx,
			"git",
			"-C", repoDir,
			"grep",
			"-n", "-I", "-F", "-i",
			q,
		)
		var stdout bytes.Buffer
		cmd.Stdout = &stdout
		err = cmd.Run()
		raw = stdout.Bytes()
		if err != nil && len(raw) == 0 {
			// Fallback for untracked / non-git directories.
			cmd2 := exec.CommandContext(
				ctx,
				"git",
				"-C", repoDir,
				"grep",
				"--no-index",
				"-n", "-I", "-F", "-i",
				q,
				".",
			)
			var stdout2 bytes.Buffer
			cmd2.Stdout = &stdout2
			err = cmd2.Run()
			raw = stdout2.Bytes()
			if err != nil && len(raw) == 0 {
				return []SearchHit{}, nil
			}
		}
	}

	hits := []SearchHit{}
	for _, line := range strings.Split(string(raw), "\n") {
		if line == "" {
			continue
		}
		// Format: path:line:text
		firstColon := strings.IndexByte(line, ':')
		if firstColon <= 0 {
			continue
		}
		rest := line[firstColon+1:]
		secondColon := strings.IndexByte(rest, ':')
		if secondColon <= 0 {
			continue
		}
		lineNo, convErr := strconv.Atoi(rest[:secondColon])
		if convErr != nil {
			continue
		}
		rel := strings.TrimPrefix(line[:firstColon], "./")
		hits = append(hits, SearchHit{
			Path: rel,
			Line: lineNo,
			Text: strings.TrimSpace(rest[secondColon+1:]),
		})
		if len(hits) >= maxHits {
			break
		}
	}

	if err != nil && len(hits) == 0 {
		return nil, fmt.Errorf("searching repository: %w", err)
	}
	return hits, nil
}

func isExitCode1(err error, target **exec.ExitError) bool {
	if err == nil {
		return false
	}
	if errors.As(err, target) {
		return (*target).ExitCode() == 1
	}
	return false
}
