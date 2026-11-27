package tui

import (
	"fmt"
	"path"
	"sort"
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
	root := &treeNode{
		isDir:    true,
		fileIdx:  -1,
		children: map[string]*treeNode{},
	}

	query := strings.ToLower(strings.TrimSpace(filterQuery))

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

	if showAll {
		for _, p := range allFiles {
			if hidePath != nil && hidePath(p) {
				continue
			}
			insertPath(p, -1, "")
		}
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
		if query != "" && !fuzzyMatch(strings.ToLower(f.Path), query) {
			continue
		}
		indices = append(indices, idx)
	}

	sort.SliceStable(indices, func(i, j int) bool {
		a := files[indices[i]]
		b := files[indices[j]]
		if sortMode == TreeSortRisk {
			ra := fileRisks[a.Path].Level
			rb := fileRisks[b.Path].Level
			if ra != rb {
				return ra > rb
			}
		}
		ca := a.Additions + a.Deletions
		cb := b.Additions + b.Deletions
		if ca != cb {
			return ca > cb
		}
		return a.Path < b.Path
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
	sort.Slice(children, func(i, j int) bool {
		if children[i].isDir != children[j].isDir {
			return children[i].isDir
		}
		return children[i].lowerName < children[j].lowerName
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
		for idx, f := range activeFiles {
			if query != "" && !fuzzyMatch(strings.ToLower(f.Path), query) {
				continue
			}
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

	for i := len(turns) - 1; i >= 0; i-- {
		t := turns[i]
		isActive := i == activeTurnIdx
		isExpanded := false
		if override, ok := expandedTurns[t.Index]; ok {
			isExpanded = override && isActive
		} else {
			isExpanded = isActive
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
			for idx, f := range activeFiles {
				if query != "" && !fuzzyMatch(strings.ToLower(f.Path), query) {
					continue
				}
				rows = append(rows, treeRow{
					path:       f.Path,
					label:      f.Path,
					depth:      1,
					fileIdx:    idx,
					status:     f.Status,
					hasChanges: true,
				})
			}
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
		isExpanded := false
		if override, ok := expandedCommits[c.Hash]; ok {
			isExpanded = override && isActive
		} else {
			isExpanded = isActive
		}

		if query != "" && !isActive && !fuzzyMatch(strings.ToLower(c.ShortHash+" "+c.Subject), query) {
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
			for idx, f := range activeFiles {
				if query != "" && !fuzzyMatch(strings.ToLower(f.Path), query) &&
					!fuzzyMatch(strings.ToLower(c.ShortHash+" "+c.Subject), query) {
					continue
				}
				rows = append(rows, treeRow{
					path:       f.Path,
					label:      f.Path,
					depth:      1,
					fileIdx:    idx,
					status:     f.Status,
					hasChanges: true,
				})
			}
		}
	}

	return rows
}
