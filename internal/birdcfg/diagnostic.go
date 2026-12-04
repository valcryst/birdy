package birdcfg

// Diagnostic is one lexical, syntactic or include problem. The lexer and parser
// keep going, so one run reports every problem a file has, not only the first.
type Diagnostic struct {
	Span    Span
	Message string
}

func (d Diagnostic) String() string {
	return d.Span.String() + ": " + d.Message
}
