package agenthook

import (
	"errors"
	"strings"
	"unicode"
)

const maxLineComparisons = 4 << 20

type sourceLines struct {
	text      []string
	endings   []string
	preferred string
}

func splitSource(source string) sourceLines {
	var lines sourceLines
	for source != "" {
		index := strings.IndexAny(source, "\r\n")
		if index < 0 {
			lines.text = append(lines.text, source)
			lines.endings = append(lines.endings, "")
			break
		}
		end := index + 1
		if source[index] == '\r' && end < len(source) && source[end] == '\n' {
			end++
		}
		if lines.preferred == "" {
			lines.preferred = source[index:end]
		}
		lines.text = append(lines.text, source[:index])
		lines.endings = append(lines.endings, source[index:end])
		source = source[end:]
	}
	if lines.preferred == "" {
		lines.preferred = "\n"
	}
	return lines
}

func (lines sourceLines) writeRange(output *strings.Builder, start, end int) {
	for index := start; index < end; index++ {
		ending := lines.endings[index]
		if ending == "" {
			ending = lines.preferred
		}
		output.WriteString(lines.text[index])
		output.WriteString(ending)
	}
}

func (lines sourceLines) writeNew(output *strings.Builder, text []string) {
	for _, line := range text {
		output.WriteString(line)
		output.WriteString(lines.preferred)
	}
}

func patchUpdate(before string, patch []string, limit int) (string, error) {
	if strings.Count(before, "\n")+strings.Count(before, "\r") > maxPatchLines {
		return "", errors.New("patch baseline exceeds the preview line limit")
	}
	lines := splitSource(before)
	var output, atEnd strings.Builder
	var cursor, searchFrom int
	comparisons := maxLineComparisons
	for len(patch) > 0 {
		hunk, rest, err := parsePatchHunk(patch)
		if err != nil {
			return "", err
		}
		patch = rest
		if hunk.anchor != "" {
			anchor := seekPatch(lines.text, []string{hunk.anchor}, searchFrom, false, &comparisons)
			if anchor < 0 {
				return "", errors.New("patch anchor does not match within the preview limit")
			}
			searchFrom = anchor + 1
		}
		if len(hunk.old) == 0 {
			lines.writeNew(&atEnd, hunk.new)
			continue
		}
		start := seekPatch(lines.text, hunk.old, searchFrom, hunk.atEOF, &comparisons)
		if start < 0 && hunk.old[len(hunk.old)-1] == "" {
			// Codex retries a trailing empty context line as an EOF sentinel.
			hunk.old = hunk.old[:len(hunk.old)-1]
			if len(hunk.new) > 0 && hunk.new[len(hunk.new)-1] == "" {
				hunk.new = hunk.new[:len(hunk.new)-1]
			}
			start = seekPatch(lines.text, hunk.old, searchFrom, hunk.atEOF, &comparisons)
		}
		if start < 0 {
			return "", errors.New("patch context does not match within the preview limit")
		}
		lines.writeRange(&output, cursor, start)
		lines.writeHunk(&output, start, hunk)
		cursor = start + len(hunk.old)
		searchFrom = cursor
		if output.Len()+atEnd.Len() > limit {
			return "", errors.New("patch output exceeds the preview limit")
		}
	}
	lines.writeRange(&output, cursor, len(lines.text))
	output.WriteString(atEnd.String())
	if output.Len() > limit {
		return "", errors.New("patch output exceeds the preview limit")
	}
	return output.String(), nil
}

func (lines sourceLines) writeHunk(output *strings.Builder, offset int, hunk patchHunk) {
	newStart := 0
	for _, common := range hunk.context {
		if common.old >= len(hunk.old) || common.new >= len(hunk.new) {
			break
		}
		lines.writeNew(output, hunk.new[newStart:common.new])
		lines.writeRange(output, offset+common.old, offset+common.old+1)
		newStart = common.new + 1
	}
	lines.writeNew(output, hunk.new[newStart:])
}

var patchPunctuation = strings.NewReplacer(
	"\u2010", "-", "\u2011", "-", "\u2012", "-", "\u2013", "-", "\u2014", "-", "\u2015", "-", "\u2212", "-",
	"\u2018", "'", "\u2019", "'", "\u201a", "'", "\u201b", "'",
	"\u201c", "\"", "\u201d", "\"", "\u201e", "\"", "\u201f", "\"",
	"\u00a0", " ", "\u2002", " ", "\u2003", " ", "\u2004", " ", "\u2005", " ", "\u2006", " ",
	"\u2007", " ", "\u2008", " ", "\u2009", " ", "\u200a", " ", "\u202f", " ", "\u205f", " ", "\u3000", " ",
)

func seekPatch(source, pattern []string, from int, eof bool, comparisons *int) int {
	if len(pattern) == 0 {
		return from
	}
	last := len(source) - len(pattern)
	if eof && last > from {
		from = last
	}
	for _, normalize := range []func(string) string{
		func(s string) string { return s },
		func(s string) string { return strings.TrimRightFunc(s, unicode.IsSpace) },
		strings.TrimSpace,
		func(s string) string { return patchPunctuation.Replace(strings.TrimSpace(s)) },
	} {
		for index := from; index <= last; index++ {
			matched := true
			for offset, expected := range pattern {
				actual := source[index+offset]
				*comparisons -= 1 + (len(actual)+len(expected))/256
				if *comparisons < 0 {
					return -1
				}
				if normalize(actual) != normalize(expected) {
					matched = false
					break
				}
			}
			if matched {
				return index
			}
		}
	}
	return -1
}
