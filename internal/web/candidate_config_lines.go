package web

import (
	"strings"

	"github.com/floreabogdan/birdy/internal/birdcfg"
)

// candidateLine is one line of the masked candidate, numbered the way bird -p
// counts it so an inventory link can name the exact line.
type candidateLine struct {
	Number int
	Text   string
}

func candidateLines(text string) []candidateLine {
	lines := strings.Split(strings.TrimSuffix(text, "\n"), "\n")
	out := make([]candidateLine, len(lines))
	for i, line := range lines {
		out[i] = candidateLine{Number: i + 1, Text: line}
	}
	return out
}

// linkStructuresToCandidate points each inventory row at the candidate line that
// carries its statement. Only a statement that occurs exactly once is linked:
// duplicates cannot be told apart after a draft moved lines.
func linkStructuresToCandidate(structures []unmodeledStructure, parsed *birdcfg.ParsedConfig, configDir, candidate string) {
	if parsed == nil || len(structures) == 0 {
		return
	}
	sources := make(map[string]string, len(parsed.Files))
	for _, file := range parsed.Files {
		if file == nil || file.Source == nil {
			continue
		}
		path, err := birdcfg.ConfigRelativePath(configDir, file.Source.Path)
		if err != nil {
			continue
		}
		sources[path] = file.Source.Text
	}
	counts := make(map[string]int)
	first := make(map[string]int)
	for index, line := range strings.Split(candidate, "\n") {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" {
			continue
		}
		counts[trimmed]++
		if _, ok := first[trimmed]; !ok {
			first[trimmed] = index + 1
		}
	}
	for i := range structures {
		statement := sourceLine(sources[structures[i].File], structures[i].Line)
		if statement != "" && counts[statement] == 1 {
			structures[i].CandidateLine = first[statement]
		}
	}
}

func sourceLine(source string, line int) string {
	if source == "" || line < 1 {
		return ""
	}
	lines := strings.Split(source, "\n")
	if line > len(lines) {
		return ""
	}
	return strings.TrimSpace(lines[line-1])
}
