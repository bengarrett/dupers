// Package task provides task execution and coordination functionality.
package task

import (
	"bytes"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"os"
	"runtime"
	"strings"
	"text/tabwriter"

	"github.com/bengarrett/dupers/internal/printer"
	"github.com/bengarrett/dupers/pkg/cmd"
	"github.com/bengarrett/dupers/pkg/cmd/task/bucket"
	"github.com/bengarrett/dupers/pkg/cmd/task/duplicate"
	"github.com/bengarrett/dupers/pkg/cmd/task/search"
	"github.com/bengarrett/dupers/pkg/database"
	"github.com/bengarrett/dupers/pkg/dupe"
	"github.com/dustin/go-humanize"
	"github.com/gookit/color"
	bolt "go.etcd.io/bbolt"
	bberr "go.etcd.io/bbolt/errors"
	"golang.org/x/text/language"
	"golang.org/x/text/message"
)

var (
	ErrArgs      = errors.New("no buckets were given as arguments")
	ErrEmptyDB   = errors.New("the database is empty with no buckets")
	ErrToFewArgs = errors.New("too few arguments were given")
	ErrCommand   = errors.New("command is unknown")
	ErrNilFlags  = errors.New("flags cannot be a nil value")
	ErrNoArgs    = errors.New("arguments cannot be empty")
	ErrUserExit  = errors.New("cannot dupe check a directory that isn't stored as a bucket")
)

const (
	Backup_   = "backup"
	Clean_    = "clean"
	Database_ = "database"
	DB_       = "db"
	Dupe_     = "dupe"
	Export_   = "export"
	Import_   = "import"
	LS_       = "ls"
	MV_       = "mv"
	RM_       = "rm"
	Search_   = "search"
	TUI_      = "tui"
	Up_       = "up"
	UpPlus_   = "up+"
	winOS     = "windows"
)

const (
	tabPadding  = 4
	description = "Dupers is the blazing-fast file duplicate checker and filename search tool."
)

// Directories checks the arguments for invalid escaped quoted paths when using the Windows cmd.exe shell.
func Directories() error {
	if runtime.GOOS != winOS {
		return nil
	}
	const minLn = 2
	if len(flag.Args()) < minLn {
		return nil
	}
	var errs error
	directories := flag.Args()[1:]
	for _, name := range directories {
		if err := cmd.WindowsChk(name); err != nil {
			errs = errors.Join(errs, err)
			continue
		}
	}
	if errs != nil {
		return errs
	}
	return nil
}

// Database parses the commands that interact with the database.
func Database(db *bolt.DB, c *dupe.Config, args ...string) error { //nolint:cyclop
	if db == nil {
		return bberr.ErrDatabaseNotOpen
	}
	if c == nil {
		return dupe.ErrNilConfig
	}
	if len(args) == 0 {
		return ErrCommand
	}
	buckets := [2]string{}
	copy(buckets[:], args)
	quiet := c.Quiet
	assumeYes := c.Yes
	if _, err := database.Check(); err != nil {
		return err
	}
	selection := args[0]
	switch selection {
	case Backup_:
		return backupDB(quiet)
	case Clean_:
		return CleanupDB(db, c)
	case DB_, Database_:
		s, err := database.Info(db)
		if err != nil {
			printer.StderrCR(err)
		}
		printl(os.Stdout, s)
	case Export_:
		return bucket.Export(db, quiet, buckets)
	case Import_:
		return bucket.Import(db, quiet, assumeYes, buckets)
	case LS_:
		return bucket.List(db, quiet, buckets)
	case MV_:
		return move(db, c, assumeYes, args...)
	case RM_:
		return bucket.Remove(db, quiet, assumeYes, buckets)
	case Up_:
		return bucket.Rescan(db, c, false, buckets)
	case UpPlus_:
		return bucket.Rescan(db, c, true, buckets)
	default:
		return ErrCommand
	}
	return nil
}

func move(db *bolt.DB, c *dupe.Config, assumeYes bool, args ...string) error {
	const src, dest = 1, 2
	s, d := "", ""
	if len(args) > src {
		s = args[src]
	}
	if len(args) > dest {
		d = args[dest]
	}
	return bucket.Move(db, c, assumeYes, s, d)
}

// Dupe parses the dupe command.
func Dupe(db *bolt.DB, c *dupe.Config, f *cmd.Flags, args ...string) error {
	if db == nil {
		return bberr.ErrDatabaseNotOpen
	}
	if c == nil {
		return dupe.ErrNilConfig
	}
	if f == nil || f.Version == nil {
		return ErrNilFlags
	}
	c.Debugger("dupe command: " + strings.Join(args, " "))

	// fetch bucket info
	b, err := database.All(db)
	if err != nil {
		return err
	}

	const source = 1
	const expected = source + 1
	count := len(args)
	switch {
	case count == 1:
		duplicate.Check(expected, args...)
		return ErrToFewArgs
	case count < expected:
		if len(b) == 0 {
			duplicate.Check(expected, args...)
			return ErrEmptyDB
		}
		return ErrArgs
	}
	if len(args) < source {
		return ErrArgs
	}
	path := args[source]
	if err := c.SetSource(path); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			printer.StderrCR(os.ErrNotExist)
			printf(os.Stdout, "File or directory path: %s\n", path)
			printer.Example("\ndupers dupe <file or directory> [buckets to lookup]")
		}
		return err
	}
	if err := SetStat(db, c, args...); err != nil {
		return err
	}
	return WalkScan(db, c, f, args...)
}

// SetStat sets and stats directories and files to scan, a bucket is the name given to database tables.
func SetStat(db *bolt.DB, c *dupe.Config, args ...string) error {
	if db == nil {
		return bberr.ErrDatabaseNotOpen
	}
	if c == nil {
		return dupe.ErrNilConfig
	}
	const minArgs = 2
	if len(args) < minArgs {
		return ErrNoArgs
	}
	buckets := args[2:]
	if len(buckets) == 0 {
		if err := c.SetAllBuckets(db); err != nil {
			return err
		}
		c.Debugger("use all buckets: " + c.BucketsStr())
		return nil
	}
	if err := c.SetBuckets(buckets...); err != nil {
		// var pathError *fs.PathError
		if pathError, ok := errors.AsType[*fs.PathError](err); ok {
			printer.StderrCR(bberr.ErrBucketNotFound)
			printf(os.Stdout, "Bucket: %s\n", pathError.Path)
			printer.Example("\ndupers dupe " + args[1] + " [buckets to lookup]")
		}
		return err
	}
	if err := StatSource(c); err != nil {
		if pathError, ok := errors.AsType[*fs.PathError](err); ok {
			printer.StderrCR(os.ErrNotExist)
			printf(os.Stdout, "Bucket: %s\n", pathError.Path)
			printer.Example("\ndupers dupe <file or directory> [buckets to lookup]")
		}
		return err
	}
	c.Debugger("use buckets: " + c.BucketsStr())
	return nil
}

// WalkScan is part of the dupe command.
func WalkScan(db *bolt.DB, c *dupe.Config, f *cmd.Flags, args ...string) error {
	if db == nil {
		return bberr.ErrDatabaseNotOpen
	}
	if c == nil {
		return dupe.ErrNilConfig
	}
	// files or directories to compare (these are not saved to database)
	if err := c.WalkSource(); err != nil {
		return err
	}
	c.Debugger("walksource complete.")
	// walk, scan and save file paths and hashes to the database
	if err := duplicate.WalkScanSave(db, c, f); err != nil {
		return err
	}
	if !c.Quiet {
		printr(os.Stdout, printer.EraseLine())
	}
	// print the found dupes
	s, err := c.Print()
	if err != nil {
		return err
	}
	printr(os.Stdout, s)
	// remove files
	if err := duplicate.Cleanup(c, f); err != nil {
		return err
	}
	// summaries
	if !c.Quiet {
		printl(os.Stdout, c.Status())
	}
	return nil
}

// Help, usage and examples.
func Help() string {
	b, w := helper()
	QuickStartHelp(w)
	CommandsHelp(w)
	ProgramOptsShort(w)
	printl(w)
	printl(w, color.Secondary.Sprint("Run ")+
		color.Info.Sprint("dupers -help <dupe|search|database|all>")+
		color.Secondary.Sprint(" for detailed options and examples."))
	if err := w.Flush(); err != nil {
		const format = "could not flush the help text: %s"
		return fmt.Sprintf(format, err)
	}
	return b.String()
}

// HelpAll returns the full help reference including all commands and examples.
func HelpAll() string {
	b, w := helper()
	QuickStartHelp(w)
	DupeHelp(w)
	SearchHelp(w)
	DatabaseHelp(w)
	ProgramOpts(w)
	if err := w.Flush(); err != nil {
		const format = "could not flush the help text: %s"
		return fmt.Sprintf(format, err)
	}
	return b.String()
}

func helper() (*bytes.Buffer, *tabwriter.Writer) {
	b := bytes.Buffer{}
	w := tabwriter.NewWriter(&b, 0, 0, tabPadding, ' ', 0)
	printl(w, description)
	return &b, w
}

func HelpDatabase() string {
	b, w := helper()
	DatabaseHelp(w)
	ProgramOpts(w)
	if err := w.Flush(); err != nil {
		const format = "could not flush the help text: %s"
		return fmt.Sprintf(format, err)
	}
	return b.String()
}

func HelpDupe() string {
	b, w := helper()
	DupeHelp(w)
	ProgramOpts(w)
	if err := w.Flush(); err != nil {
		const format = "could not flush the help text: %s"
		return fmt.Sprintf(format, err)
	}
	return b.String()
}

func HelpSearch() string {
	b, w := helper()
	SearchHelp(w)
	ProgramOpts(w)
	if err := w.Flush(); err != nil {
		const format = "could not flush the help text: %s"
		return fmt.Sprintf(format, err)
	}
	return b.String()
}

// Search parses the commands that handle search.
func Search(db *bolt.DB, f *cmd.Flags, test bool, args ...string) error {
	if db == nil {
		return bberr.ErrDatabaseNotOpen
	}
	if f == nil || f.Filename == nil || f.Exact == nil || f.Quiet == nil {
		return ErrNilFlags
	}
	count := len(args)
	if count == 0 {
		return ErrArgs
	}
	if err := search.CmdErr(count, test); err != nil {
		return err
	}
	const minArgs = 2
	if len(args) < minArgs {
		return ErrArgs
	}
	term, buckets := args[1], []string{}
	if count > minArgs {
		buckets = args[minArgs:]
	}
	matches, err := search.Compare(db, f, term, buckets)
	if err != nil {
		return err
	}
	printr(os.Stdout, dupe.Print(*f.Quiet, *f.Exact, term, matches))
	if !*f.Quiet {
		total := 0
		if matches != nil {
			total = len(*matches)
		}
		printl(os.Stdout, cmd.SearchSummary(total, term, *f.Exact, *f.Filename))
	}
	return nil
}

// backupDB saves the database to a binary file.
func backupDB(quiet bool) error {
	name, writ, err := database.Backup()
	if err != nil {
		return err
	}
	if quiet {
		printl(os.Stdout, name)
	}
	const format = "A new copy of the database (%s) is at: %s"
	s := fmt.Sprintf(format, humanize.Bytes(safesize(writ)), name)
	printer.Quiet(quiet, s)
	return nil
}

func safesize(i int64) uint64 {
	if i < 0 {
		return 0
	}
	return uint64(i)
}

// CleanupDB cleans and compacts the database.
func CleanupDB(db *bolt.DB, c *dupe.Config) error {
	if db == nil {
		return bberr.ErrDatabaseNotOpen
	}
	if c == nil {
		return dupe.ErrNilConfig
	}
	if err := database.Clean(db, c.Quiet, c.Debug); err != nil {
		if b := errors.Is(err, database.ErrNoClean); !b {
			return err
		}
		printer.StderrCR(err)
	}
	if err := database.Compact(db, c.Debug); err != nil {
		if b := errors.Is(err, database.ErrNoCompact); !b {
			return err
		}
	}
	return nil
}

// StatSource checks the path arguments supplied to the dupe command.
func StatSource(c *dupe.Config) error {
	if c == nil {
		return dupe.ErrNilConfig
	}
	isDir, files, verses, err := c.StatSource()
	if err != nil {
		return err
	}
	// handle any problems
	p := message.NewPrinter(language.English)
	verb := "Buckets"
	if len(c.Buckets) == 1 {
		verb = "Bucket"
	}
	src := c.GetSource()
	w := os.Stdout
	if isDir {
		printr(w, "Directory to check:")
	} else {
		printr(w, "File to check:")
	}
	printl(w)
	if verses == 0 {
		printf(w, " %s ", src)
	} else {
		printf(w, " %s ", color.Warn.Sprint(src))
	}
	if !isDir {
		stat, err := os.Stat(src)
		if err != nil {
			return err
		}
		printf(w, "(%s)", color.Info.Sprintf("%s bytes", p.Sprint(stat.Size())))
	} else {
		printf(w, "(%s)", color.Info.Sprintf("%s files", p.Sprint(files)))
	}
	printl(w)
	printl(w)
	printf(w, "%s to lookup, for finding duplicates:", verb)
	printl(w)
	printf(w, " %s ", c.BucketsStr())
	if verses == 0 {
		printf(w, "(%s)", color.Danger.Sprintf("%s files", p.Sprint(verses)))
		printl(w)
		printl(w)
		printl(os.Stderr, color.Danger.Sprintf("The %s to lookup contains no files", strings.ToLower(verb)))
		return bucket.ErrBucketEmpty
	}
	printf(w, "(%s)", color.Info.Sprintf("%s files", p.Sprint(verses)))
	printl(w)
	printl(w)
	if isDir {
		return dirPrompt(w, c)
	}
	return nil
}

func dirPrompt(w io.Writer, c *dupe.Config) error {
	printl(w, "About to scan and save this directory to the database:")
	printf(w, " %s", c.BucketsStr())
	printl(w)
	printl(w)
	if !printer.AskYN("Is this what you want (no will exit)", c.Yes, printer.Yes) {
		return ErrUserExit
	}
	return nil
}
