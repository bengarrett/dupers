// © Ben Garrett https://github.com/bengarrett/dupers

// Package bucket provides bucket-related command functionality.
package bucket

import (
	"errors"
	"fmt"
	"io"
	"os"
	"sort"
	"strings"

	"github.com/bengarrett/dupers/internal/printer"
	"github.com/bengarrett/dupers/pkg/database"
	"github.com/bengarrett/dupers/pkg/dupe"
	"github.com/gookit/color"
	bolt "go.etcd.io/bbolt"
	bberr "go.etcd.io/bbolt/errors"
	"golang.org/x/text/language"
	"golang.org/x/text/message"
	"golang.org/x/text/number"
)

var (
	ErrDatabaseName = errors.New("database has no bucket with this name")
	ErrImport       = errors.New("import filepath is missing")
	ErrNewName      = errors.New("a new directory is required")
	ErrBucketNil    = errors.New("bucket cannot be empty")
	ErrBucketEmpty  = errors.New("bucket contains no files")
)

const (
	dmv  = "mv"
	dim  = "import"
	dls  = "ls"
	drm  = "rm"
	dup  = "up"
	dupp = "up+"
)

func printl(w io.Writer, a ...any) {
	_, _ = fmt.Fprintln(w, a...)
}

func printf(w io.Writer, format string, a ...any) {
	_, _ = fmt.Fprintf(w, format, a...)
}

// Check prints the missing bucket name error.
// If an error exists an exit code will be returned.
func Check(term, cmd, name string) int {
	if name != "" {
		return 0
	}
	printer.StderrCR(ErrDatabaseName)
	printf(os.Stderr, "Cannot %s the bucket as no bucket name was provided.\n", term)
	if cmd == dmv {
		printer.Example(fmt.Sprintf("\ndupers %s <bucket name> <new directory>", cmd))
		return 1
	}
	printer.Example(fmt.Sprintf("\ndupers %s <bucket name>", cmd))
	return 1
}

func checkBucket(cmd, name string, err error) error {
	if errors.Is(err, bberr.ErrBucketNotFound) {
		printer.StderrCR(ErrDatabaseName)
		printf(os.Stdout, "Bucket name: %s\n", name)
		printer.Example("\ndupers " + cmd + " <bucket name>")
	}
	return err
}

// Export the bucket as a CSV file.
func Export(db *bolt.DB, quiet bool, args [2]string) error {
	if db == nil {
		return bberr.ErrDatabaseNotOpen
	}
	const cmd = "export"
	name := args[1]
	if code := Check(cmd, cmd, name); code > 0 {
		return ErrBucketNil
	}
	bucket, err := database.Abs(name)
	if err != nil {
		return err
	}
	if err := database.Exist(db, bucket); err != nil {
		return checkBucket(cmd, bucket, err)
	}
	exp, err := database.CSVExport(db, bucket)
	if err != nil {
		return err
	}
	s := fmt.Sprintf("%s %s\n", color.Secondary.Sprint("Bucket name:"), color.Debug.Sprint(bucket))
	s += "The exported bucket file is at: " + exp
	printer.Quiet(quiet, s)
	if quiet {
		printl(os.Stdout, exp)
	}
	return nil
}

// Import a CSV file into the database.
func Import(db *bolt.DB, quiet, assumeYes bool, args [2]string) error {
	if db == nil {
		return bberr.ErrDatabaseNotOpen
	}
	help := fmt.Sprintf("\ndupers %s <filepath>", dim)
	if args[1] == "" {
		printl(os.Stderr, "Cannot import file as no filepath was provided.")
		printer.Example(help)
		return ErrImport
	}
	name, err := database.Abs(args[1])
	if err != nil {
		return err
	}
	if _, err = os.Stat(name); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			printl(os.Stderr, "Cannot import file as the filepath is incorrect.")
			printer.Example(help)
		}
		return err
	}
	r, err := database.CSVImport(db, name, assumeYes)
	if err != nil {
		return err
	}
	p := message.NewPrinter(language.English)
	s := p.Sprintf("\rSuccessfully imported %d records.", number.Decimal(r))
	printer.Quiet(quiet, s)
	return nil
}

// List the content of a bucket to the stdout.
func List(db *bolt.DB, quiet bool, args [2]string) error {
	if db == nil {
		return bberr.ErrDatabaseNotOpen
	}
	const cmd = dls
	name := args[1]
	if code := Check("list", cmd, name); code > 0 {
		return ErrBucketNil
	}
	bucket, err := database.Abs(name)
	if err != nil {
		return err
	}
	if err := database.Exist(db, bucket); err != nil {
		return checkBucket(dls, bucket, err)
	}
	list, err := database.List(db, bucket)
	if err != nil {
		return err
	}
	// sort the filenames
	names := make([]string, 0, len(list))
	for name := range list {
		names = append(names, string(name))
	}
	w := os.Stdout
	sort.Strings(names)
	for _, name := range names {
		sum := list[database.Filepath(name)]
		printf(w, "%x %s\n", sum, name)
	}
	if cnt := len(list); !quiet && cnt > 0 {
		p := message.NewPrinter(language.English)
		printf(w, "%s %s\n", color.Primary.Sprint(p.Sprint(number.Decimal(cnt))),
			color.Secondary.Sprint("items listed. Checksums are 32 byte, SHA-256 (FIPS 180-4)."))
	}
	return nil
}

// Move renames a bucket by duplicating it to a new bucket location.
func Move(db *bolt.DB, c *dupe.Config, assumeYes bool, src, dest string) error {
	if db == nil {
		return bberr.ErrDatabaseNotOpen
	}
	if c == nil {
		return dupe.ErrNilConfig
	}
	const cmd = dmv
	if code := Check("move and rename", cmd, src); code > 0 {
		return ErrBucketNil
	}
	bucket, err := database.Abs(src)
	if err != nil {
		return err
	}
	w := os.Stdout
	if err := database.Exist(db, bucket); err != nil {
		if errors.Is(err, bberr.ErrBucketNotFound) {
			printer.StderrCR(ErrDatabaseName)
			printf(w, "\nBucket name: %s\n", bucket)
			printer.Example("dupers mv <bucket name> <new directory>")
		}
		return fmt.Errorf("%w: %s", err, bucket)
	}
	if dest == "" {
		printl(os.Stderr, "\nCannot move bucket within the database as no new directory was provided.")
		printer.Example(fmt.Sprintf("dupers mv %s <new directory>", src))
		return ErrNewName
	}
	target, err := database.Abs(dest)
	if err != nil {
		return err
	}
	if !c.Quiet {
		printf(w, "%s\t%s\n%s\t%s\n",
			color.Secondary.Sprint("Bucket name:"), color.Debug.Sprint(bucket),
			"New name:", color.Debug.Sprint(target))
		printl(w, "Renames the database bucket, but this does not make changes to the file system.")
		if !printer.AskYN("Rename bucket", assumeYes, printer.No) {
			return nil
		}
	}
	if err := database.Rename(db, bucket, target); err != nil {
		if errors.Is(err, database.ErrSameName) {
			printl(os.Stderr, "\nCannot move the bucket to the same directory as its current directory.")
			printer.Example(fmt.Sprintf("dupers mv %s <new directory>\n", src))
		}
		return err
	}
	return nil
}

// Remove the bucket from the database.
func Remove(db *bolt.DB, quiet, assumeYes bool, args [2]string) error {
	if db == nil {
		return bberr.ErrDatabaseNotOpen
	}
	bucket := args[1]
	const cmd = drm
	if code := Check("remove", cmd, bucket); code > 0 {
		return ErrBucketNil
	}
	name, err := database.Abs(bucket)
	if err != nil {
		return err
	}
	if err := database.Exist(db, name); err != nil {
		return checkBucket(cmd, name, err)
	}
	items, err := database.Count(db, name)
	if err != nil {
		return err
	}
	if !quiet {
		w := os.Stdout
		printf(w, "%s\t%s\n", color.Secondary.Sprint("Bucket:"), color.Debug.Sprint(name))
		p := message.NewPrinter(language.English)
		printf(w, "%s\t%s\n", color.Secondary.Sprint("Items:"), color.Debug.Sprint(p.Sprint(items)))
		if !printer.AskYN("Remove this bucket from the database", assumeYes, printer.No) {
			return nil
		}
	}
	if err := removeBucket(db, name, bucket); err != nil {
		return err
	}
	s := fmt.Sprintf("Removed bucket from the database: '%s'\n", name)
	printer.Quiet(quiet, s)
	return nil
}

func removeBucket(db *bolt.DB, name, retry string) error {
	err := database.Remove(db, name)
	if errors.Is(err, bberr.ErrBucketNotFound) {
		// retry with the original argument
		if err1 := database.Remove(db, retry); err1 != nil {
			if errors.Is(err1, bberr.ErrBucketNotFound) {
				return bucketNotFound(db, name, err1)
			}
			return err
		}
	}
	return err
}

func bucketNotFound(db *bolt.DB, name string, err error) error {
	if db == nil {
		return bberr.ErrBucketNotFound
	}
	printer.StderrCR(err)
	w := os.Stdout
	printf(w, "Bucket to remove: %s\n", color.Danger.Sprint(name))
	buckets, err2 := database.All(db)
	if err2 != nil {
		return err2
	}
	if len(buckets) == 0 {
		printl(w, "There are no buckets in the database")
		printer.ErrFatal(nil)
	}
	printf(w, "Buckets in use:   %s\n",
		strings.Join(buckets, "\n\t\t  "))
	printer.ErrFatal(nil)
	return nil
}

// Rescan the bucket for changes with the file system.
func Rescan(db *bolt.DB, c *dupe.Config, archives bool, args [2]string) error {
	if db == nil {
		return bberr.ErrDatabaseNotOpen
	}
	if c == nil {
		return dupe.ErrNilConfig
	}
	cmd := dup
	if archives {
		cmd = dupp
	}
	if code := Check("add or update", cmd, args[1]); code > 0 {
		return ErrBucketNil
	}
	name := args[1]
	path, err := database.Abs(name)
	if err != nil {
		return err
	}
	bucket := dupe.Bucket(path)
	if archives {
		if err := c.WalkArchiver(db, bucket); err != nil {
			return err
		}
	} else if err := c.WalkDir(db, bucket); err != nil {
		return err
	}
	if !c.Quiet {
		printl(os.Stdout, c.Status())
	}
	return nil
}
