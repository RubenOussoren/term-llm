package tools

import "sort"

// mergeBlocks combines two matchBlocks into one, deduplicating shared lines.
// Lines present in both blocks are shown once; a line that is a match in
// either block is marked as a match in the result.
func mergeBlocks(a, b matchBlock) matchBlock {
	lines := make([]blockLine, len(a.lines), len(a.lines)+len(b.lines))
	copy(lines, a.lines)
	a.lines = lines
	merged, _ := mergeOwnedBlocks(a, b, nil)
	return merged
}

// mergeOwnedBlocks reuses the growing block and its index across consecutive
// merges. Non-monotonic input keeps the original sort and duplicate behavior.
func mergeOwnedBlocks(a, b matchBlock, byNum map[int]int) (matchBlock, map[int]int) {
	ordered := true
	if byNum == nil {
		byNum = make(map[int]int, len(a.lines)+len(b.lines))
		for i, line := range a.lines {
			ordered = ordered && (i == 0 || a.lines[i-1].number < line.number)
			byNum[line.number] = i
		}
	}
	for _, line := range b.lines {
		if i, ok := byNum[line.number]; ok {
			a.lines[i].isMatch = a.lines[i].isMatch || line.isMatch
			continue
		}
		ordered = ordered && (len(a.lines) == 0 || a.lines[len(a.lines)-1].number < line.number)
		byNum[line.number] = len(a.lines)
		a.lines = append(a.lines, line)
	}
	if !ordered {
		sort.Slice(a.lines, func(i, j int) bool { return a.lines[i].number < a.lines[j].number })
		byNum = nil // sorting invalidates the index
	}
	return a, byNum
}

// pendingsToBlocks converts raw parsed matches to display blocks, merging
// adjacent matches whose context windows overlap or are contiguous.
func pendingsToBlocks(pending []pendingMatch) []matchBlock {
	var blocks []matchBlock
	var byNum map[int]int
	for i := range pending {
		b := pendingToBlock(&pending[i])
		if len(blocks) > 0 && blocks[len(blocks)-1].filePath == b.filePath {
			last := blocks[len(blocks)-1]
			lastLine := last.lines[len(last.lines)-1].number
			firstLine := b.lines[0].number
			if firstLine <= lastLine+1 {
				blocks[len(blocks)-1], byNum = mergeOwnedBlocks(last, b, byNum)
				continue
			}
		}
		blocks = append(blocks, b)
		byNum = nil
	}
	return blocks
}
