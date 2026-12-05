package configmap

import (
	"strings"

	"github.com/floreabogdan/birdy/internal/birdcfg"
)

// FilterBlockText renders a named filter the way a create writes it, which is
// also the block the form previews.
func FilterBlockText(name, body string) string {
	if body == "" {
		return "filter " + name + " {\n}"
	}
	return "filter " + name + " {\n" + body + "\n}"
}

// TrimFilterBody removes blank lines around a filter body and keeps the
// indentation inside it, so an edit posts back the code the file already carries.
func TrimFilterBody(body string) string {
	body = strings.TrimRight(body, " \t\r\n")
	return strings.TrimLeft(body, "\r\n")
}

// filterBodyText reads the body out of the file a filter block stands in.
func filterBodyText(src string, node *birdcfg.Node) string {
	open, closeAt, ok := blockBodyOffsets(src, node)
	if !ok {
		return ""
	}
	return TrimFilterBody(src[open+1 : closeAt])
}

// blockBodyOffsets returns the byte of the opening brace and the offset of the
// closing one. The head of a block holds no brace, so the first one in its span
// opens the body.
func blockBodyOffsets(src string, node *birdcfg.Node) (int, int, bool) {
	start, end := node.Span.Start.Offset, node.Span.End.Offset
	if start < 0 || end > len(src) || end < start {
		return 0, 0, false
	}
	open := strings.IndexByte(src[start:end], '{')
	closeAt := closingBraceOffset(src, node)
	if open < 0 || closeAt < 0 || closeAt < start+open {
		return 0, 0, false
	}
	return start + open, closeAt, true
}
