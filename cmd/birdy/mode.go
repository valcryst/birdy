package main

import (
	"bufio"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"github.com/floreabogdan/birdy/internal/render"
	"github.com/floreabogdan/birdy/internal/renderinput"
	"github.com/floreabogdan/birdy/internal/snapshot"
	"github.com/floreabogdan/birdy/internal/store"
)

type modeSwitchOptions struct {
	root     string
	birdConf string
	in       io.Reader
	out      io.Writer
	// skipPrompt bypasses the type-back confirmation that guards a full
	// replacement.
	skipPrompt bool
}

// cmdConfigMode is the only switch between config modes after "birdy init"; the
// web UI shows the mode but offers no switch.
func cmdConfigMode(args []string) error {
	target := ""
	if len(args) > 0 && !strings.HasPrefix(args[0], "-") {
		target = args[0]
		args = args[1:]
	}
	fs := flag.NewFlagSet("config-mode", flag.ExitOnError)
	dbPath := fs.String("db", defaultDBPath, "path to birdy's SQLite database")
	root := fs.String("root", "/", "directory absolute include paths are anchored at, the anchor of the config tree")
	birdConf := fs.String("bird-conf", defaultConfigDir+"/bird.conf", "path to the config entry file")
	skipPrompt := fs.Bool("yes", false, "switch without the interactive confirmation (for scripts)")
	fs.Parse(args)

	st, err := openInstallDatabase(*dbPath)
	if err != nil {
		return err
	}
	defer st.Close()

	opts := modeSwitchOptions{root: *root, birdConf: *birdConf, in: os.Stdin, out: os.Stdout, skipPrompt: *skipPrompt}
	switch target {
	case "":
		return printConfigMode(st)
	case store.ConfigModeAdaptive:
		return switchToAdaptiveMode(st, opts)
	case store.ConfigModeNative:
		return switchToNativeMode(st, opts)
	default:
		return fmt.Errorf("config-mode: unknown mode %q (want adaptive or native)", target)
	}
}

// openInstallDatabase refuses a path with no database: store.Open would create
// one for a typo, and a pending restore replaces the file on the next start.
func openInstallDatabase(path string) (*store.Store, error) {
	if err := snapshot.ApplyPendingRestore(path, nil); err != nil {
		return nil, fmt.Errorf("config-mode: apply pending restore: %w", err)
	}
	if _, err := os.Stat(path); err != nil {
		return nil, fmt.Errorf("config-mode: open database: %w", err)
	}
	st, err := store.Open(path)
	if err != nil {
		return nil, fmt.Errorf("config-mode: open database: %w", err)
	}
	return st, nil
}

func storedSettings(st *store.Store) (store.Settings, error) {
	settings, ok, err := st.GetSettings()
	if err != nil {
		return store.Settings{}, fmt.Errorf("config-mode: read settings: %w", err)
	}
	if !ok {
		return store.Settings{}, fmt.Errorf("config-mode: this database is not initialized (run \"birdy init\" first)")
	}
	return settings, nil
}

func pendingConfigApply(st *store.Store) (store.ConfigVersion, bool, error) {
	pending, waiting, err := st.PendingConfigVersion()
	if err != nil {
		return store.ConfigVersion{}, false, fmt.Errorf("config-mode: check for a pending apply: %w", err)
	}
	return pending, waiting, nil
}

// refuseWhilePending blocks a switch while an apply waits for confirm or
// rollback, because that candidate was computed under the old mode. The store
// re-checks inside its transaction, which closes the gap to the write.
func refuseWhilePending(st *store.Store) error {
	pending, waiting, err := pendingConfigApply(st)
	if err != nil {
		return err
	}
	if !waiting {
		return nil
	}
	return fmt.Errorf("config-mode: apply %d is still pending (until %s); confirm or roll it back first",
		pending.ID, pending.Deadline.UTC().Format(time.RFC3339))
}

func printConfigMode(st *store.Store) error {
	settings, err := storedSettings(st)
	if err != nil {
		return err
	}
	fmt.Printf("config mode: %s\n", settings.ConfigMode)
	if settings.ConfigMode == store.ConfigModeAdaptive {
		writeConfigBaseline(os.Stdout, settings.ConfigBaseline)
	} else {
		fmt.Println("birdy renders the whole config from its model; hand edits are lost on the next apply.")
	}
	pending, waiting, err := pendingConfigApply(st)
	if err != nil {
		return err
	}
	if waiting {
		fmt.Printf("apply %d is pending, so a mode switch is refused until it is confirmed or rolled back.\n", pending.ID)
	}
	return nil
}

// switchToAdaptiveMode adopts the files on disk as the baseline later applies
// diff against; it writes no config file and triggers no reload.
func switchToAdaptiveMode(st *store.Store, opts modeSwitchOptions) error {
	settings, err := storedSettings(st)
	if err != nil {
		return err
	}
	disk, err := readDiskConfig(opts.root, opts.birdConf)
	if err != nil {
		return fmt.Errorf("config-mode adaptive: %w", err)
	}
	if err := refuseWhilePending(st); err != nil {
		return err
	}
	fmt.Fprintln(opts.out, "Adopting these files as the adaptive baseline:")
	writeConfigBaseline(opts.out, disk.baseline)
	if settings.ConfigMode == store.ConfigModeAdaptive {
		fmt.Fprintf(opts.out, "Already adaptive; the baseline is refreshed, %d file(s) differed from the previous one.\n",
			countChangedBaselineFiles(settings.ConfigBaseline, disk.baseline))
	}
	if err := st.AdoptConfigBaseline(disk.baseline); err != nil {
		return configModeWriteError(store.ConfigModeAdaptive, err)
	}
	fmt.Fprintln(opts.out, "\nConfig mode is now adaptive. No config file was written and BIRD was not reloaded.")
	return nil
}

// switchToNativeMode shows the full replacement and switches only on explicit
// confirmation; the switch itself writes no config file and triggers no reload.
func switchToNativeMode(st *store.Store, opts modeSwitchOptions) error {
	settings, err := storedSettings(st)
	if err != nil {
		return err
	}
	if settings.ConfigMode == store.ConfigModeNative {
		fmt.Fprintln(opts.out, "Config mode is already native, nothing to do.")
		return nil
	}
	if err := refuseWhilePending(st); err != nil {
		return err
	}
	// The adopted baseline names the live files; the flags only cover an adaptive
	// install without one.
	if !settings.ConfigBaseline.Empty() {
		opts.root, opts.birdConf = settings.ConfigBaseline.Root, settings.ConfigBaseline.Entry
	}
	disk, err := readDiskConfig(opts.root, opts.birdConf)
	if err != nil {
		return fmt.Errorf("config-mode native: %w", err)
	}
	rendered, err := renderNativeConfig(st)
	if err != nil {
		return err
	}
	if settings.ConfigBaseline.LogicalHash != disk.baseline.LogicalHash {
		fmt.Fprintln(opts.out, "Note: the files on disk no longer match the adopted baseline; the diff shows them as they are.")
	}
	fmt.Fprintf(opts.out, "Full replacement: native writes the rendered config over these %d file(s). Secrets are masked.\n\n",
		len(disk.baseline.Files))
	added, removed := writeReplacementDiff(opts.out, render.MaskPasswords(disk.logical), rendered)
	switch {
	case added == 0 && removed == 0:
		fmt.Fprintln(opts.out, "\nThe files on disk already match the rendered config.")
	default:
		fmt.Fprintf(opts.out, "\n%d lines added, %d removed.\n", added, removed)
	}
	fmt.Fprintln(opts.out, "\nThe switch writes no config file and does not reload BIRD. The next apply replaces the file set in full.")
	if !opts.skipPrompt {
		if err := confirmConfigModeSwitch(opts.out, opts.in, store.ConfigModeNative); err != nil {
			return err
		}
	}
	if err := st.SwitchToNativeConfigMode(); err != nil {
		return configModeWriteError(store.ConfigModeNative, err)
	}
	fmt.Fprintln(opts.out, "Config mode is now native.")
	return nil
}

// renderNativeConfig renders what a native apply would write, masked because
// the operator may paste it elsewhere.
func renderNativeConfig(st *store.Store) (string, error) {
	in, reason, err := renderinput.BuildInput(st, true)
	if err != nil {
		return "", fmt.Errorf("config-mode native: %w", err)
	}
	if reason != "" {
		return "", fmt.Errorf("config-mode native: %s", reason)
	}
	cfg, err := render.Config(in)
	if err != nil {
		return "", fmt.Errorf("config-mode native: render config: %w", err)
	}
	return cfg, nil
}

// confirmConfigModeSwitch asks the mode name back, so a stray Enter cannot
// approve a full replacement; a closed stdin counts as no answer.
func confirmConfigModeSwitch(out io.Writer, in io.Reader, want string) error {
	fmt.Fprintf(out, "\nType %q to switch, anything else aborts: ", want)
	line, err := bufio.NewReader(in).ReadString('\n')
	if err != nil && !errors.Is(err, io.EOF) {
		return fmt.Errorf("config-mode: read confirmation: %w", err)
	}
	if strings.TrimSpace(line) != want {
		return fmt.Errorf("config-mode: %q was not confirmed, the mode is unchanged (pass --yes for a scripted switch)", want)
	}
	return nil
}

// configModeWriteError spells out the one refusal worth explaining: an apply
// that became pending after the pre-check. The store refused the whole
// transaction, so nothing was written.
func configModeWriteError(mode string, err error) error {
	if errors.Is(err, store.ErrConfigApplyPending) {
		return fmt.Errorf("config-mode %s: an apply became pending meanwhile, the mode is unchanged", mode)
	}
	return fmt.Errorf("config-mode %s: %w", mode, err)
}
