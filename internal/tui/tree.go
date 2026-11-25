package tui

import (
	"path"
	"sort"
	"strings"

	"github.com/lang/rexeditor/internal/snapshot"
)

type treeNode struct {
	name      string
	fullPath  string
	isDir     bool
	fileIdx   int // >= 0 for files, -1 for directories
	status    string
	additions int
	deletions int
	children  map[string]*treeNode
}

// treeRow is a single flattened visible row in the sidebar file tree.
type treeRow struct {
	path      string
	label     string
	depth     int
	isDir     bool
	expanded  bool
	fileIdx   int // >= 0 for files, -1 for directories
	status    string
	additions int
	deletions int
}

// buildTreeRows builds a path-first collapsible tree from changed files, applies
// single-child directory chain compression, and filters by query (case-insensitive subsequence/substring).
func buildTreeRows(
	files []snapshot.FileChange,
	collapsed map[string]bool,
	filterQuery string,
) []treeRow {
	root := &treeNode{
		isDir:    true,
		fileIdx:  -1,
		children: map[string]*treeNode{},
	}

	query := strings.ToLower(strings.TrimSpace(filterQuery))
	for idx, f := range files {
		clean := path.Clean(strings.ReplaceAll(f.Path, "\\", "/"))
		if query != "" && !fuzzyMatch(strings.ToLower(clean), query) {
			continue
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
				child.fileIdx = idx
				child.status = f.Status
				child.additions = f.Additions
				child.deletions = f.Deletions
			}
			cur = child
		}
	}

	rollupStats(root)

	rows := []treeRow{}
	flattenNode(root, 0, collapsed, query != "", &rows)
	return rows
}

func rollupStats(n *treeNode) (int, int) {
	if !n.isDir {
		return n.additions, n.deletions
	}
	addSum := 0
	delSum := 0
	for _, c := range n.children {
		a, d := rollupStats(c)
		addSum += a
		delSum += d
	}
	n.additions = addSum
	n.deletions = delSum
	return addSum, delSum
}

func flattenNode(
	parent *treeNode,
	depth int,
	collapsed map[string]bool,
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
				path:      c.fullPath,
				label:     c.name,
				depth:     depth,
				isDir:     false,
				fileIdx:   c.fileIdx,
				status:    c.status,
				additions: c.additions,
				deletions: c.deletions,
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

		isExpanded := forceExpand || !collapsed[cur.fullPath]
		*out = append(*out, treeRow{
			path:      cur.fullPath,
			label:     label,
			depth:     depth,
			isDir:     true,
			expanded:  isExpanded,
			fileIdx:   -1,
			additions: cur.additions,
			deletions: cur.deletions,
		})

		if isExpanded {
			flattenNode(cur, depth+1, collapsed, forceExpand, out)
		}
	}
}

func fuzzyMatch(target, query string) bool {
	if strings.Contains(target, query) {
		return true
	}
	ti := 0
	for qi := 0; qi < len(query); qi++ {
		found := false
		for ti < len(target) {
			if target[ti] == query[qi] {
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
