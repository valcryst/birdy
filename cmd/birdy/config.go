package main

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/floreabogdan/birdy/internal/birdcfg"
)

// configUsage lists the subcommands, which the flag sets beside them cannot.
const configUsage = `Usage:
  birdy config parse [flags] <bird.conf>    parse the config and its includes, read-only
  birdy config check [flags] <bird.conf>    check the config with bird -p of BIRD 3.3.x
  birdy config migrate [flags] <bird.conf>  show the 3.3.x candidate, its diff and check
`

// cmdConfig runs the local config subcommands; none of them opens the database,
// dials the control socket or writes a file.
func cmdConfig(args []string) error {
	if len(args) == 0 {
		return errors.New("usage: birdy config parse|check|migrate [flags] <bird.conf>")
	}
	switch args[0] {
	case "parse":
		return cmdConfigParse(args[1:])
	case "check":
		return cmdConfigCheck(args[1:])
	case "migrate":
		return cmdConfigMigrate(args[1:])
	case "help", "-h", "--help":
		fmt.Fprint(os.Stderr, configUsage)
		return nil
	default:
		return fmt.Errorf("config: unknown subcommand %q", args[0])
	}
}

// cmdConfigParse touches no database, no daemon and no file.
func cmdConfigParse(args []string) error {
	fs := flag.NewFlagSet("config parse", flag.ExitOnError)
	root := fs.String("root", "/", "directory that absolute include paths are anchored at")
	fs.Parse(args)

	path := fs.Arg(0)
	if path == "" {
		return fmt.Errorf("config parse: missing path to the config file")
	}
	target, err := resolveConfigTarget(*root, path)
	if err != nil {
		return fmt.Errorf("config parse: %w", err)
	}

	parsed := birdcfg.ParseConfigTree(target.Root, target.Entry)
	for _, file := range parsed.Files {
		fmt.Printf("%-60s %4d statements\n", file.Source.Path, len(file.Nodes))
	}
	if len(parsed.Diagnostics) == 0 {
		fmt.Printf("ok: %d files parsed\n", len(parsed.Files))
		return nil
	}
	for _, diagnostic := range parsed.Diagnostics {
		fmt.Fprintln(os.Stderr, diagnostic)
	}
	return fmt.Errorf("config parse: %d diagnostics", len(parsed.Diagnostics))
}

// configTarget is an absolute root plus the entry path below it, as
// ParseConfigTree takes them.
type configTarget struct {
	Root  string
	Entry string
}

// resolveConfigTarget keeps the anchors apart because absolute includes are
// read from the root: a file outside it cannot be parsed the way BIRD sees it.
func resolveConfigTarget(root, path string) (configTarget, error) {
	absRoot, err := filepath.Abs(root)
	if err != nil {
		return configTarget{}, fmt.Errorf("resolve root %q: %w", root, err)
	}
	entry, err := configEntryPath(absRoot, path)
	if err != nil {
		return configTarget{}, err
	}
	return configTarget{Root: absRoot, Entry: entry}, nil
}

func configEntryPath(root, path string) (string, error) {
	absPath, err := filepath.Abs(path)
	if err != nil {
		return "", fmt.Errorf("resolve %q: %w", path, err)
	}
	rel, err := filepath.Rel(root, absPath)
	if err != nil {
		return "", fmt.Errorf("%q against root %q: %w", path, root, err)
	}
	if rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return "", fmt.Errorf("%q is outside the include root %q", path, root)
	}
	return filepath.ToSlash(rel), nil
}

type configTargetFlags struct {
	Target configTarget
	Binary string
}

// parseConfigTargetFlags returns an unprefixed error so the caller names its
// own subcommand.
func parseConfigTargetFlags(command string, args []string) (configTargetFlags, error) {
	fs := flag.NewFlagSet(command, flag.ExitOnError)
	root := fs.String("root", "/", "directory that absolute include paths are anchored at")
	binary := fs.String("bird-binary", defaultBirdBinary, "bird binary the config is checked with; must be BIRD 3.3.x")
	fs.Parse(args)

	path := fs.Arg(0)
	if path == "" {
		return configTargetFlags{}, errors.New("missing path to the config file")
	}
	target, err := resolveConfigTarget(*root, path)
	if err != nil {
		return configTargetFlags{}, err
	}
	return configTargetFlags{Target: target, Binary: *binary}, nil
}

func pluralSuffix(n int) string {
	if n == 1 {
		return ""
	}
	return "s"
}

// writeDiagnostics labels each line, since one report also carries warnings and
// skipped steps.
func writeDiagnostics(w io.Writer, diagnostics []birdcfg.Diagnostic) {
	for _, diagnostic := range diagnostics {
		fmt.Fprintln(w, "error: "+diagnostic.String())
	}
}
