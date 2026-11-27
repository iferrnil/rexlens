package tui

import "github.com/lang/rexeditor/internal/snapshot"

type stitchedLine struct {
	line         snapshot.DiffLine
	hunkIdx      int
	isFirstInHnk bool
}

// stitchFullFileDiff merges unchanged lines from fullLines around the file's diff hunks
// so the user sees the entire file from line 1 to EOF with all additions, deletions,
// and word-level highlights preserved inline.
func stitchFullFileDiff(file snapshot.FileChange, fullLines []string) []stitchedLine {
	if len(fullLines) == 0 || file.Status == "D" || len(file.Hunks) == 0 {
		return nil
	}

	out := make([]stitchedLine, 0, len(fullLines)+file.Deletions)
	curOld := 1
	curNew := 1

	for hunkIdx, h := range file.Hunks {
		targetNew := h.NewStart
		if h.NewCount == 0 && h.NewStart > 0 {
			targetNew = h.NewStart + 1
		}
		if targetNew < 1 {
			targetNew = 1
		}

		// Emit unchanged lines before this hunk.
		for curNew < targetNew && curNew <= len(fullLines) {
			out = append(out, stitchedLine{
				line: snapshot.DiffLine{
					Kind:    snapshot.LineContext,
					OldLine: curOld,
					NewLine: curNew,
					Text:    fullLines[curNew-1],
				},
				hunkIdx: -1,
			})
			curOld++
			curNew++
		}

		inChangeBlock := false
		for _, l := range h.Lines {
			// Skip overlapping context lines if adjacent hunks touch.
			if l.Kind == snapshot.LineContext && l.NewLine > 0 && l.NewLine < curNew {
				continue
			}

			isFirst := false
			if l.Kind == snapshot.LineContext {
				inChangeBlock = false
			} else if !inChangeBlock {
				isFirst = true
				inChangeBlock = true
			}

			out = append(out, stitchedLine{
				line:         l,
				hunkIdx:      hunkIdx,
				isFirstInHnk: isFirst,
			})

			switch l.Kind {
			case snapshot.LineContext:
				if l.OldLine > 0 {
					curOld = l.OldLine + 1
				}
				if l.NewLine > 0 {
					curNew = l.NewLine + 1
				}
			case snapshot.LineDel:
				if l.OldLine > 0 {
					curOld = l.OldLine + 1
				}
			case snapshot.LineAdd:
				if l.NewLine > 0 {
					curNew = l.NewLine + 1
				}
			}
		}
	}

	// Emit remaining unchanged lines to EOF.
	for curNew <= len(fullLines) {
		out = append(out, stitchedLine{
			line: snapshot.DiffLine{
				Kind:    snapshot.LineContext,
				OldLine: curOld,
				NewLine: curNew,
				Text:    fullLines[curNew-1],
			},
			hunkIdx: -1,
		})
		curOld++
		curNew++
	}

	return out
}
