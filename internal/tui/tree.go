package tui

import (
	"fmt"
	"path"
	"sort"
	"strings"

	"github.com/lang/rexeditor/internal/snapshot"
)

type treeNode struct {
	name       string
	fullPath   string
	isDir      bool
	fileIdx    int // >= 0 for changed files, -1 for unchanged files or directories
	status     string
	hasChanges bool
	additions  int
	deletions  int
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
	additions  int
	deletions  int
}

// buildTreeRows builds a path-first collapsible tree from either all repository files
// (marking changed files and their ancestor directories, like rexmod/VS Code) or only changed files.
// By default, all unchanged directories start collapsed and only directories containing changed files open.
func buildTreeRows(
	files []snapshot.FileChange,
	allFiles []string,
	showAll bool,
	dirExpanded map[string]bool,
	filterQuery string,
) []treeRow {
	root := &treeNode{
		isDir:    true,
		fileIdx:  -1,
		children: map[string]*treeNode{},
	}

	query := strings.ToLower(strings.TrimSpace(filterQuery))

	insertPath := func(rawPath string, fileIdx int, status string, adds, dels int) {
		clean := path.Clean(strings.ReplaceAll(rawPath, "\\", "/"))
		if clean == "." || clean == "" {
			return
		}
		if query != "" && !fuzzyMatch(strings.ToLower(clean), query) {
			return
		}

		parts := strings.Split(clean, "/")
		cur := root
		curPath := ""
		for i, part := range parts {
			if curPath == "" {
				curPath = part
			} else {
				curPath = curPath + "/" + part
			}

			isFile := i == len(parts)-1
			child, ok := cur.children[part]
			if !ok {
				child = &treeNode{
					name:     part,
					fullPath: curPath,
					isDir:    !isFile,
					fileIdx:  -1,
					children: map[string]*treeNode{},
				}
				cur.children[part] = child
			}
			if isFile {
				child.isDir = false
				if fileIdx >= 0 {
					child.fileIdx = fileIdx
					child.status = status
					child.hasChanges = true
					child.additions = adds
					child.deletions = dels
				}
			}
			cur = child
		}
	}

	if showAll {
		for _, p := range allFiles {
			insertPath(p, -1, "", 0, 0)
		}
	}

	// Overlay changed files (including deleted files not present in ls-files).
	for idx, f := range files {
		insertPath(f.Path, idx, f.Status, f.Additions, f.Deletions)
	}

	rollupStats(root)

	rows := []treeRow{}
	flattenNode(root, 0, dirExpanded, query != "", &rows)
	return rows
}

func rollupStats(n *treeNode) (int, int, bool) {
	if !n.isDir {
		return n.additions, n.deletions, n.hasChanges
	}
	addSum := 0
	delSum := 0
	changed := false
	for _, c := range n.children {
		a, d, ch := rollupStats(c)
		addSum += a
		delSum += d
		if ch {
			changed = true
		}
	}
	n.additions = addSum
	n.deletions = delSum
	n.hasChanges = changed
	return addSum, delSum, changed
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
		return strings.ToLower(children[i].name) < strings.ToLower(children[j].name)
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
				additions:  c.additions,
				deletions:  c.deletions,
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
			hasChanges: cur.hasChanges,
			additions:  cur.additions,
			deletions:  cur.deletions,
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
	queryRunes := []rune(query)
	ti := 0
	for _, qr := range queryRunes {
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
				additions:  f.Additions,
				deletions:  f.Deletions,
			})
		}
		return rows
	}

	for i := len(turns) - 1; i >= 0; i-- {
		t := turns[i]
		isActive := i == activeTurnIdx
		isExpanded := false
		if override, ok := expandedTurns[i]; ok {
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
					additions:  f.Additions,
					deletions:  f.Deletions,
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
	expandedCommits map[int]bool,
	filterQuery string,
) []treeRow {
	rows := []treeRow{}
	query := strings.ToLower(strings.TrimSpace(filterQuery))

	for i, c := range commits {
		isActive := i == activeCommitIdx
		isExpanded := false
		if override, ok := expandedCommits[i]; ok {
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
					additions:  f.Additions,
					deletions:  f.Deletions,
				})
			}
		}
	}

	return rows
}
