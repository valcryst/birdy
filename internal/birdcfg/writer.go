package birdcfg

import (
	"cmp"
	"errors"
	"fmt"
	"slices"
	"strings"
)

var ErrEditOutsideFile = errors.New("edit span is outside the file")

var ErrEditFileMismatch = errors.New("edit span names another file")

var ErrEditOverlap = errors.New("edit spans overlap")

var ErrEditSplitsToken = errors.New("edit span cuts through a token")

// Edit replaces one half-open byte range of one config file. Span is a span the
// parser produced, so an edit addresses the bytes a node covers.
//
// Only the bytes inside Span change: the trivia before it, meaning the comment and
// the indentation of a statement, is copied unchanged, so a caller that replaces a
// statement keeps its leading comment unless the edit starts before it.
type Edit struct {
	Span Span
	Text string
}

// ApplyEdits returns the file's source text with the edits applied. Every byte
// outside the edited spans is copied unchanged, so a targeted change leaves the rest
// of the file byte-identical.
//
// Edits are validated rather than trusted: each one must name this file, lie inside
// its source text, start and end on a token boundary, and no two may claim the same
// byte. The order they are passed in does not matter; edits starting at the same
// offset keep the given order.
//
// The spans are the parsed ones, so a caller collects every edit for a file before
// applying them; a second round would need the re-parsed file. FileSet.Parse gates a
// whole candidate before anything is written.
func ApplyEdits(file *File, edits []Edit) (string, error) {
	if file == nil || file.Source == nil {
		return "", errors.New("edit error: file has no source")
	}
	src := file.Source.Text
	ordered, err := orderedEdits(file.Source.Path, len(src), edits)
	if err != nil {
		return "", err
	}
	if len(ordered) == 0 {
		return src, nil
	}
	if err := assertTokenBoundaries(file.Source.Path, src, ordered); err != nil {
		return "", err
	}
	return spliceEdits(src, ordered), nil
}

func orderedEdits(path string, size int, edits []Edit) ([]Edit, error) {
	ordered := slices.Clone(edits)
	slices.SortStableFunc(ordered, func(a, b Edit) int {
		return cmp.Compare(a.Span.Start.Offset, b.Span.Start.Offset)
	})
	for i, edit := range ordered {
		if err := checkEditSpan(path, size, edit.Span); err != nil {
			return nil, err
		}
		if i > 0 && edit.Span.Start.Offset < ordered[i-1].Span.End.Offset {
			return nil, fmt.Errorf("%w: [%d,%d) and [%d,%d)", ErrEditOverlap,
				ordered[i-1].Span.Start.Offset, ordered[i-1].Span.End.Offset,
				edit.Span.Start.Offset, edit.Span.End.Offset)
		}
	}
	return ordered, nil
}

func checkEditSpan(path string, size int, span Span) error {
	if span.File != path {
		return fmt.Errorf("%w: %q, want %q", ErrEditFileMismatch, span.File, path)
	}
	if span.Start.Offset < 0 || span.Start.Offset > span.End.Offset || span.End.Offset > size {
		return fmt.Errorf("%w: [%d,%d) of %d bytes", ErrEditOutsideFile,
			span.Start.Offset, span.End.Offset, size)
	}
	return nil
}

// Trivia is editable, so a boundary inside a comment or a blank line is fine: those
// bytes belong to no token.
func assertTokenBoundaries(path, src string, ordered []Edit) error {
	// The lexical diagnostics are not needed here: every byte still ends up in
	// some token, so the boundaries are correct even for an invalid file.
	tokens, _ := LexConfigText(path, src)
	index := 0
	for _, edit := range ordered {
		for _, offset := range [2]int{edit.Span.Start.Offset, edit.Span.End.Offset} {
			for index < len(tokens) && tokens[index].Span.End.Offset <= offset {
				index++
			}
			if index == len(tokens) {
				return nil
			}
			if token := tokens[index]; token.Span.Start.Offset < offset {
				return fmt.Errorf("%w: offset %d is inside %q", ErrEditSplitsToken, offset, token.Text)
			}
		}
	}
	return nil
}

func spliceEdits(src string, ordered []Edit) string {
	var out strings.Builder
	out.Grow(len(src))
	cursor := 0
	for _, edit := range ordered {
		out.WriteString(src[cursor:edit.Span.Start.Offset])
		out.WriteString(edit.Text)
		cursor = edit.Span.End.Offset
	}
	out.WriteString(src[cursor:])
	return out.String()
}
