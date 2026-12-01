package tui

import (
	"cmp"
	"fmt"
	"path"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/lang/rexlens/internal/snapshot"
)

// TreeSortMode controls how files are ordered in the sidebar tree.
type TreeSortMode uint8

// Supported sidebar file sorting modes.
const (
	TreeSortPath TreeSortMode = iota
	TreeSortRisk
	TreeSortChurn
)

// Next cycles through TreeSortPath -> TreeSortRisk -> TreeSortChurn -> TreeSortPath.
func (s TreeSortMode) Next() TreeSortMode {
	switch s {
	case TreeSortPath:
		return TreeSortRisk
	case TreeSortRisk:
		return TreeSortChurn
	default:
		return TreeSortPath
	}
}

// Label returns a short display label for the active sort mode.
func (s TreeSortMode) Label() string {
	switch s {
	case TreeSortRisk:
		return "risk"
	case TreeSortChurn:
		return "churn"
	default:
		return "path"
	}
}

type treeNode struct {
	name       string
	lowerName  string
	fullPath   string
	isDir      bool
	fileIdx    int // >= 0 for changed files, -1 for unchanged files or directories
	status     string
	hasChanges bool
	children   map[string]*treeNode
}

// treeRow is a single flattened visible row in the sidebar tree (file/dir, turn node, or commit node).
type treeRow struct {
	path       string
	label      string
	prefix     string // optional colored prefix (e.g. short commit hash)
	depth      int
	isDir      bool
	expanded   bool
	groupKind  string // "", "turn", "commit"
	groupIdx   int    // index into turns or commits when groupKind != ""
	fileIdx    int    // >= 0 for changed files, -1 for unchanged files or group/dir nodes
	status     string
	hasChanges bool
}

func cleanSlashPath(rawPath string) string {
	if rawPath != "" &&
		rawPath != "." && rawPath != ".." &&
		rawPath[0] != '/' && rawPath[len(rawPath)-1] != '/' &&
		!strings.Contains(rawPath, "\\") &&
		!strings.Contains(rawPath, "//") &&
		!strings.HasPrefix(rawPath, "./") && !strings.HasPrefix(rawPath, "../") &&
		!strings.Contains(rawPath, "/./") && !strings.Contains(rawPath, "/../") &&
		!strings.HasSuffix(rawPath, "/.") && !strings.HasSuffix(rawPath, "/..") {
		return rawPath
	}
	return path.Clean(strings.ReplaceAll(rawPath, "\\", "/"))
}

func fuzzyMatchFold(target, lowerQuery string) bool {
	if lowerQuery == "" {
		return true
	}
	qi := 0
	for i := 0; i < len(target); i++ {
		tb := target[i]
		qb := lowerQuery[qi]
		if tb >= utf8.RuneSelf || qb >= utf8.RuneSelf {
			return fuzzyMatch(strings.ToLower(target), lowerQuery)
		}
		if tb >= 'A' && tb <= 'Z' {
			tb += 'a' - 'A'
		}
		if tb == qb {
			qi++
			if qi == len(lowerQuery) {
				return true
			}
		}
	}
	return false
}

func buildTreeRowsFiltered(
	files []snapshot.FileChange,
	allFiles []string,
	showAll bool,
	dirExpanded map[string]bool,
	filterQuery string,
	hidePath func(path string) bool,
) []treeRow {
	query := strings.ToLower(strings.TrimSpace(filterQuery))
	if !showAll {
		return buildGroupedChangedRows(files, dirExpanded, query, hidePath)
	}

	root := &treeNode{
		isDir:    true,
		fileIdx:  -1,
		children: map[string]*treeNode{},
	}

	insertPath := func(rawPath string, fileIdx int, status string) {
		clean := cleanSlashPath(rawPath)
		if clean == "." || clean == "" {
			return
		}
		if query != "" && !fuzzyMatchFold(clean, query) {
			return
		}

		cur := root
		start := 0
		for start < len(clean) {
			slash := strings.IndexByte(clean[start:], '/')
			end := len(clean)
			if slash >= 0 {
				end = start + slash
			}
			part := clean[start:end]
			curPath := clean[:end]
			isFile := slash < 0

			if cur.children == nil {
				cur.children = map[string]*treeNode{}
			}
			child, ok := cur.children[part]
			if !ok {
				child = &treeNode{
					name:      part,
					lowerName: strings.ToLower(part),
					fullPath:  curPath,
					isDir:     !isFile,
					fileIdx:   -1,
				}
				cur.children[part] = child
			}
			if isFile {
				child.isDir = false
				if fileIdx >= 0 {
					child.fileIdx = fileIdx
					child.status = status
					child.hasChanges = true
				}
			}
			cur = child
			if slash < 0 {
				break
			}
			start = end + 1
		}
	}

	for _, p := range allFiles {
		if hidePath != nil && hidePath(p) {
			continue
		}
		insertPath(p, -1, "")
	}

	// Overlay changed files (including deleted files not present in ls-files).
	for idx, f := range files {
		if hidePath != nil && hidePath(f.Path) {
			continue
		}
		insertPath(f.Path, idx, f.Status)
	}

	rollupStats(root)

	rows := make([]treeRow, 0, min(max(len(files), 32), 512))
	flattenNode(root, 0, dirExpanded, query != "", &rows)
	return rows
}

func buildGroupedChangedRows(
	files []snapshot.FileChange,
	dirExpanded map[string]bool,
	query string,
	hidePath func(path string) bool,
) []treeRow {
	type groupedFile struct {
		path      string
		base      string
		lowerBase string
		fileIdx   int
		status    string
	}
	type dirGroup struct {
		dir      string
		lowerDir string
		status   string
		bestPrio int
		files    []groupedFile
	}

	byDir := make(map[string]*dirGroup)
	var rootFiles []groupedFile

	for idx, f := range files {
		if hidePath != nil && hidePath(f.Path) {
			continue
		}
		clean := cleanSlashPath(f.Path)
		if clean == "." || clean == "" {
			continue
		}
		if query != "" && !fuzzyMatchFold(clean, query) {
			continue
		}

		dir := path.Dir(clean)
		base := path.Base(clean)
		gf := groupedFile{
			path:      f.Path,
			base:      base,
			lowerBase: strings.ToLower(base),
			fileIdx:   idx,
			status:    f.Status,
		}
		if dir == "." {
			rootFiles = append(rootFiles, gf)
			continue
		}

		g, ok := byDir[dir]
		if !ok {
			g = &dirGroup{
				dir:      dir,
				lowerDir: strings.ToLower(dir),
			}
			byDir[dir] = g
		}
		g.files = append(g.files, gf)
		if p := statusPriority(f.Status); p > g.bestPrio {
			g.bestPrio = p
			g.status = f.Status
		}
	}

	groups := make([]*dirGroup, 0, len(byDir))
	for _, g := range byDir {
		slices.SortStableFunc(g.files, func(a, b groupedFile) int {
			if c := cmp.Compare(a.lowerBase, b.lowerBase); c != 0 {
				return c
			}
			return cmp.Compare(a.path, b.path)
		})
		groups = append(groups, g)
	}
	slices.SortStableFunc(groups, func(a, b *dirGroup) int {
		if c := cmp.Compare(a.lowerDir, b.lowerDir); c != 0 {
			return c
		}
		return cmp.Compare(a.dir, b.dir)
	})
	slices.SortStableFunc(rootFiles, func(a, b groupedFile) int {
		if c := cmp.Compare(a.lowerBase, b.lowerBase); c != 0 {
			return c
		}
		return cmp.Compare(a.path, b.path)
	})

	rows := make([]treeRow, 0, len(groups)+len(files))
	for _, g := range groups {
		isExpanded := true
		if query != "" {
			isExpanded = true
		} else if ov, ok := dirExpanded[g.dir]; ok {
			isExpanded = ov
		}
		rows = append(rows, treeRow{
			path:       g.dir,
			label:      g.dir,
			depth:      0,
			isDir:      true,
			expanded:   isExpanded,
			fileIdx:    -1,
			status:     g.status,
			hasChanges: true,
		})
		if isExpanded {
			for _, f := range g.files {
				rows = append(rows, treeRow{
					path:       f.path,
					label:      f.base,
					depth:      1,
					fileIdx:    f.fileIdx,
					status:     f.status,
					hasChanges: true,
				})
			}
		}
	}
	for _, f := range rootFiles {
		rows = append(rows, treeRow{
			path:       f.path,
			label:      f.base,
			depth:      0,
			fileIdx:    f.fileIdx,
			status:     f.status,
			hasChanges: true,
		})
	}
	return rows
}

func buildSortedFileRows(
	files []snapshot.FileChange,
	sortMode TreeSortMode,
	fileRisks map[string]snapshot.FileRisk,
	filterQuery string,
	hidePath func(path string) bool,
) []treeRow {
	query := strings.ToLower(strings.TrimSpace(filterQuery))
	indices := make([]int, 0, len(files))
	for idx, f := range files {
		if hidePath != nil && hidePath(f.Path) {
			continue
		}
		if query != "" && !fuzzyMatchFold(f.Path, query) {
			continue
		}
		indices = append(indices, idx)
	}

	slices.SortStableFunc(indices, func(i, j int) int {
		a := files[i]
		b := files[j]
		if sortMode == TreeSortRisk {
			if c := cmp.Compare(fileRisks[b.Path].Level, fileRisks[a.Path].Level); c != 0 {
				return c
			}
		}
		if c := cmp.Compare(b.Additions+b.Deletions, a.Additions+a.Deletions); c != 0 {
			return c
		}
		return cmp.Compare(a.Path, b.Path)
	})

	rows := make([]treeRow, 0, len(indices))
	for _, idx := range indices {
		f := files[idx]
		rows = append(rows, treeRow{
			path:       f.Path,
			label:      f.Path,
			depth:      0,
			fileIdx:    idx,
			status:     f.Status,
			hasChanges: true,
		})
	}
	return rows
}

func statusPriority(st string) int {
	switch strings.ToUpper(strings.TrimSpace(st)) {
	case "D":
		return 4
	case "M", "T":
		return 3
	case "R":
		return 2
	case "A", "?":
		return 1
	default:
		return 0
	}
}

func rollupStats(n *treeNode) bool {
	if !n.isDir {
		return n.hasChanges
	}
	changed := false
	bestStatus := ""
	bestPrio := 0
	for _, c := range n.children {
		ch := rollupStats(c)
		if ch {
			changed = true
			if p := statusPriority(c.status); p > bestPrio {
				bestPrio = p
				bestStatus = c.status
			}
		}
	}
	n.hasChanges = changed
	n.status = bestStatus
	return changed
}

func flattenNode(
	parent *treeNode,
	depth int,
	dirExpanded map[string]bool,
	forceExpand bool,
	out *[]treeRow,
) {
	children := make([]*treeNode, 0, len(parent.children))
	for _, c := range parent.children {
		children = append(children, c)
	}
	slices.SortFunc(children, func(a, b *treeNode) int {
		if a.isDir != b.isDir {
			if a.isDir {
				return -1
			}
			return 1
		}
		if c := cmp.Compare(a.lowerName, b.lowerName); c != 0 {
			return c
		}
		return cmp.Compare(a.name, b.name)
	})

	for _, c := range children {
		if !c.isDir {
			*out = append(*out, treeRow{
				path:       c.fullPath,
				label:      c.name,
				depth:      depth,
				isDir:      false,
				fileIdx:    c.fileIdx,
				status:     c.status,
				hasChanges: c.hasChanges,
			})
			continue
		}

		// Compress single-child directory chains (e.g. internal/snapshot -> "internal/snapshot").
		label := c.name
		cur := c
		for cur.isDir && len(cur.children) == 1 {
			var only *treeNode
			for _, child := range cur.children {
				only = child
			}
			if only == nil || !only.isDir {
				break
			}
			label += "/" + only.name
			cur = only
		}

		var isExpanded bool
		if forceExpand {
			isExpanded = true
		} else if override, ok := dirExpanded[cur.fullPath]; ok {
			isExpanded = override
		} else {
			// Default: all directories collapsed except those containing changed files.
			isExpanded = cur.hasChanges
		}
		*out = append(*out, treeRow{
			path:       cur.fullPath,
			label:      label,
			depth:      depth,
			isDir:      true,
			expanded:   isExpanded,
			fileIdx:    -1,
			status:     cur.status,
			hasChanges: cur.hasChanges,
		})

		if isExpanded {
			flattenNode(cur, depth+1, dirExpanded, forceExpand, out)
		}
	}
}

func fuzzyMatch(target, query string) bool {
	if strings.Contains(target, query) {
		return true
	}
	targetRunes := []rune(target)
	ti := 0
	for _, qr := range query {
		found := false
		for ti < len(targetRunes) {
			if targetRunes[ti] == qr {
				ti++
				found = true
				break
			}
			ti++
		}
		if !found {
			return false
		}
	}
	return true
}

func appendFilteredFileRows(rows []treeRow, files []snapshot.FileChange, depth int, query string, matchAll bool) []treeRow {
	for idx, f := range files {
		if !matchAll && query != "" && !fuzzyMatchFold(f.Path, query) {
			continue
		}
		rows = append(rows, treeRow{
			path:       f.Path,
			label:      f.Path,
			depth:      depth,
			fileIdx:    idx,
			status:     f.Status,
			hasChanges: true,
		})
	}
	return rows
}

// buildTurnTreeRows builds a newest-first collapsible tree of agent turns and the active turn's changed files.
func buildTurnTreeRows(
	turns []snapshot.TurnRecord,
	activeTurnIdx int,
	activeFiles []snapshot.FileChange,
	expandedTurns map[int]bool,
	filterQuery string,
) []treeRow {
	rows := []treeRow{}
	query := strings.ToLower(strings.TrimSpace(filterQuery))

	if len(turns) == 0 {
		return appendFilteredFileRows(rows, activeFiles, 0, query, false)
	}

	for i := len(turns) - 1; i >= 0; i-- {
		t := turns[i]
		isActive := i == activeTurnIdx
		isExpanded := isActive
		if override, ok := expandedTurns[t.Index]; ok {
			isExpanded = override && isActive
		}

		agentTag := ""
		if t.Agent != "" {
			agentTag = " · " + t.Agent
		}
		label := fmt.Sprintf("Turn %d%s · %s", t.Index, agentTag, t.StartedAt.Local().Format("15:04"))

		rows = append(rows, treeRow{
			path:       fmt.Sprintf("turn:%d", i),
			label:      label,
			depth:      0,
			isDir:      true,
			expanded:   isExpanded,
			groupKind:  "turn",
			groupIdx:   i,
			fileIdx:    -1,
			hasChanges: isActive && len(activeFiles) > 0,
		})

		if isActive && isExpanded {
			rows = appendFilteredFileRows(rows, activeFiles, 1, query, false)
		}
	}

	return rows
}

// buildCommitTreeRows builds a collapsible Git Commit Tree where expanding any commit
// displays the files changed in that commit.
func buildCommitTreeRows(
	commits []snapshot.CommitInfo,
	activeCommitIdx int,
	activeFiles []snapshot.FileChange,
	expandedCommits map[string]bool,
	filterQuery string,
) []treeRow {
	rows := []treeRow{}
	query := strings.ToLower(strings.TrimSpace(filterQuery))

	for i, c := range commits {
		isActive := i == activeCommitIdx
		isExpanded := isActive
		if override, ok := expandedCommits[c.Hash]; ok {
			isExpanded = override && isActive
		}

		commitMatches := query == "" || fuzzyMatchFold(c.ShortHash+" "+c.Subject, query)
		if !isActive && !commitMatches {
			continue
		}

		rows = append(rows, treeRow{
			path:       "commit:" + c.Hash,
			prefix:     c.ShortHash,
			label:      c.Subject,
			depth:      0,
			isDir:      true,
			expanded:   isExpanded,
			groupKind:  "commit",
			groupIdx:   i,
			fileIdx:    -1,
			hasChanges: isActive && len(activeFiles) > 0,
		})

		if isActive && isExpanded {
			rows = appendFilteredFileRows(rows, activeFiles, 1, query, commitMatches)
		}
	}

	return rows
}
