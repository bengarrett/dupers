// © Ben Garrett https://github.com/bengarrett/dupers

// Dupers is a blazing-fast file duplicate checker and filename search tool.
package main

import (
	"bytes"
	_ "embed"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"runtime"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/bengarrett/dupers/internal/printer"
	"github.com/bengarrett/dupers/pkg/cmd"
	"github.com/bengarrett/dupers/pkg/cmd/task"
	"github.com/bengarrett/dupers/pkg/config"
	"github.com/bengarrett/dupers/pkg/database"
	"github.com/bengarrett/dupers/pkg/dupe"
	"github.com/bengarrett/dupers/pkg/tui"
	"github.com/carlmjohnson/versioninfo"
	"github.com/gookit/color"
	bolt "go.etcd.io/bbolt"
)

var ErrCmd = errors.New("command is unknown")

// logo.txt by sensenstahl
//
//go:embed internal/logo.txt
var brand string

// version only gets updated when built using GoReleaser.
var version = "0.0.0"

const (
	author   = "Ben Garrett"
	homepage = "https://github.com/bengarrett/dupers"
)

func printl(w io.Writer, a ...any) {
	_, _ = fmt.Fprintln(w, a...)
}

func printf(w io.Writer, format string, a ...any) {
	_, _ = fmt.Fprintf(w, format, a...)
}

func withDB(open func() (*bolt.DB, error), fn func(*bolt.DB) error) error {
	db, err := open()
	if err != nil {
		return err
	}
	runErr := fn(db)
	if cErr := db.Close(); cErr != nil {
		return errors.Join(runErr, fmt.Errorf("database task error: %w", cErr))
	}
	return runErr
}

func stripGlobalFlags(args []string) []string {
	filtered := make([]string, 0, len(args))
	for _, s := range args {
		switch strings.ToLower(s) {
		case "-d", "-debug", "--debug",
			"-m", "-mono", "--mono",
			"-q", "-quiet", "--quiet",
			"-h", "-help", "--help",
			"-y", "-yes", "--yes",
			"-v", "-version", "--version":
			continue
		default:
			filtered = append(filtered, s)
		}
	}
	return filtered
}

func tasks(selection string, c *dupe.Config, f cmd.Flags, args ...string) error {
	switch selection {
	case task.Dupe_:
		return withDB(database.OpenWrite, func(db *bolt.DB) error {
			return task.Dupe(db, c, &f, args...)
		})
	case task.Search_:
		return withDB(database.OpenRead, func(db *bolt.DB) error {
			return task.Search(db, &f, false, args...)
		})
	case task.TUI_:
		return withDB(database.OpenWrite, func(db *bolt.DB) error {
			return tui.Run(db, !color.Enable, version)
		})
	case task.Backup_, task.Database_, task.DB_, task.Export_, task.LS_:
		return withDB(database.OpenRead, func(db *bolt.DB) error {
			return task.Database(db, c, args...)
		})
	case task.Clean_, task.Import_, task.MV_, task.RM_, task.Up_, task.UpPlus_:
		return withDB(database.OpenWrite, func(db *bolt.DB) error {
			return task.Database(db, c, args...)
		})
	default:
		return fmt.Errorf("%w: %q", ErrCmd, selection)
	}
}

func main() {
	const ok, bad = 0, 1
	var (
		alias cmd.Aliases
		cfg   dupe.Config
		flg   cmd.Flags
	)
	cfg.SetTimer()
	flg.Define()
	alias.Define()
	flag.Usage = func() {
		_, _ = fmt.Fprint(os.Stderr, task.Help())
	}
	flag.Parse()

	cfg = *flg.Aliases(&alias, &cfg)
	if *alias.Mono || *flg.Mono {
		color.Enable = false
	}

	help, err := taskHelpVer(&alias, &flg)
	if err != nil {
		printer.ErrFatal(err)
	}
	if help != "" {
		_, _ = fmt.Fprint(os.Stdout, help)
		os.Exit(ok)
	}

	if err := task.Directories(); err != nil {
		printer.ErrFatal(err)
	}

	selection := task.TUI_
	args := stripGlobalFlags(flag.Args())
	if len(args) > 0 {
		selection = strings.ToLower(args[0])
	}
	cfg.Debugger("command selection: " + selection)
	if err := tasks(selection, &cfg, flg, args...); err != nil {
		if errors.Is(err, ErrCmd) {
			unknownExit(selection)
		}
		if errors.Is(err, database.ErrNotFound) {
			os.Exit(ok)
		}
		if errors.Is(err, database.ErrZeroByte) {
			os.Exit(bad)
		}
		cfg.Debugger("error details: " + fmt.Sprintf("%+v", err))
		printer.ErrFatal(err)
	}
}

// unknownExit prints the command is unknown helper error and exits.
func unknownExit(s string) {
	w := os.Stderr
	printer.StderrCR(ErrCmd)
	printf(w, "Command: '%s'", s)
	printl(w)
	printl(w)
	_, _ = fmt.Fprint(w, "See the help for the available commands and options:")
	printl(w)
	printer.Example("dupers -help")

	os.Exit(1)
}

// taskHelpVer returns the help or version options.
func taskHelpVer(a *cmd.Aliases, f *cmd.Flags) (string, error) {
	noArgs := len(flag.Args()) == 0
	if *f.Version && *f.Debug {
		return task.Debug(a, f)
	}
	if *a.Help || *f.Help {
		selection := ""
		if !noArgs {
			selection = strings.ToLower(flag.Args()[0])
		}
		switch selection {
		case task.Dupe_:
			return task.HelpDupe(), nil
		case task.Search_:
			return task.HelpSearch(), nil
		case task.Database_, task.DB_:
			return task.HelpDatabase(), nil
		case "all":
			return task.HelpAll(), nil
		default:
			return task.Help(), nil
		}
	}
	if *a.Version || *f.Version {
		return about(*f.Quiet), nil
	}
	// no commands or arguments: launch TUI if configured, otherwise show help
	if noArgs {
		if config.Load().DefaultTUI {
			return "", nil
		}
		return task.Help(), nil
	}
	return "", nil
}

// about returns the program branding and information.
func about(quiet bool) string {
	const width = 45
	exe, err := cmd.Self()
	if err != nil {
		printer.StderrCR(err)
	}
	w := new(bytes.Buffer)
	if !quiet {
		printl(w, brand+"\n")
		printl(w, ralign(width, "dupers v"+version))
		printl(w, ralign(width, fmt.Sprintf("%s %s", copyright(), author)))
		printl(w, color.Primary.Sprint(ralign(width, homepage)))
		printl(w)
	}
	printf(w, "  %s    %s\n", color.Secondary.Sprint("build:"), commit())
	printf(w, "  %s %s/%s\n", color.Secondary.Sprint("platform:"),
		runtime.GOOS, runtime.GOARCH)
	printf(w, "  %s       %s\n", color.Secondary.Sprint("go:"),
		strings.Replace(runtime.Version(), "go", "v", 1))
	printf(w, "  %s     %s\n", color.Secondary.Sprint("path:"), exe)
	return w.String()
}

// ralign aligns the string to the right of the terminal using space padding.
func ralign(maxWidth int, s string) string {
	l := utf8.RuneCountInString(s)
	if l >= maxWidth {
		return s
	}
	diff := maxWidth - l
	return fmt.Sprintf("%s%s", strings.Repeat(" ", diff), s)
}

// copyright year range for this program.
func copyright() string {
	const initYear = 2021
	t := versioninfo.LastCommit
	s := fmt.Sprintf("© %d-", initYear)
	if t.Year() > initYear {
		s += t.Local().Format("06") //nolint:gosmopolitan
	} else {
		s += time.Now().Format("06")
	}
	return s
}

// commit returns a formatted, git commit description for this repository,
// including tag version and date.
func commit() string {
	s := ""
	c := versioninfo.Short()

	if c == "devel" {
		return c
	}
	if c != "" {
		s += c + ", "
	}
	if l := lastCommit(); l != "" {
		s += "built on " + l
	}
	if s == "" {
		return "n/a"
	}
	return strings.TrimSpace(s)
}

func lastCommit() string {
	d := versioninfo.LastCommit
	if d.IsZero() {
		return ""
	}
	return d.Local().Format("2006 Jan 2 15:04") //nolint:gosmopolitan
}
