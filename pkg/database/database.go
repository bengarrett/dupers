// Package database interacts with Dupers bbolt database and buckets.
package database

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"text/tabwriter"

	"github.com/bengarrett/dupers/internal/printer"
	"github.com/bengarrett/dupers/pkg/database/bucket"
	"github.com/dustin/go-humanize"
	"github.com/gookit/color"
	bolt "go.etcd.io/bbolt"
	bberr "go.etcd.io/bbolt/errors"
	"golang.org/x/text/language"
	"golang.org/x/text/message"
	"golang.org/x/text/number"
)

type (
	// Bucket is the absolute path to the directory that is used as the bucket name.
	Bucket string
	// Filepath is the absolute path to a file used as a map key.
	Filepath string
	// Lists are a collection of fetched filepaths and their SHA256 checksums.
	Lists map[Filepath][32]byte
	// Matches are a collection of fetched filepaths and the bucket they were sourced from.
	Matches map[Filepath]Bucket
)

const (
	PrivateFile fs.FileMode = 0o600 // PrivateFile mode means only the owner has read/write access.
	PrivateDir  fs.FileMode = 0o700 // PrivateDir mode means only the owner has read/write/dir access.

	NotFound = "This is okay as one will be created when using the dupe or search commands."

	backupTime = "20060102-150405"
	boltName   = "dupers.db"
	csvName    = "dupers-export.csv"
	subdir     = "dupers"
	winOS      = "windows"
	tabPadding = 4
	tabWidth   = 8
)

var (
	ErrClose     = errors.New("cannot close file or item")
	ErrEmpty     = errors.New("database is empty and contains no items")
	ErrNoCompact = errors.New("compression has not reduced the database size")
	ErrNoClean   = errors.New("database has nothing to clean")
	ErrNoTerm    = errors.New("cannot compare an empty term")
	ErrNotFound  = errors.New("database file does not exist")
	ErrSameName  = errors.New("bucket target is the same as the bucket name")
	ErrZeroByte  = errors.New("database is a zero byte file and is unusable")
)

func printl(w io.Writer, a ...any) {
	_, _ = fmt.Fprintln(w, a...)
}

func printf(w io.Writer, format string, a ...any) {
	_, _ = fmt.Fprintf(w, format, a...)
}

// Abs returns an absolute representation of the named bucket.
func Abs(name string) (string, error) {
	return bucket.Abs(name)
}

// AbsB returns an absolute representation of the named bucket.
func AbsB(name string) ([]byte, error) {
	s, err := bucket.Abs(name)
	return []byte(s), err
}

// All returns every stored bucket within the database.
func All(db *bolt.DB) ([]string, error) {
	if db == nil {
		return nil, bberr.ErrDatabaseNotOpen
	}
	var names []string
	if err := db.View(func(tx *bolt.Tx) error {
		return tx.ForEach(func(name []byte, b *bolt.Bucket) error {
			if v := tx.Bucket(name); v == nil {
				return fmt.Errorf("%w: %s", bberr.ErrBucketNotFound, string(name))
			}
			names = append(names, string(name))
			return nil
		})
	}); err != nil {
		return nil, err
	}

	return names, nil
}

// Check returns size and existence of the database file.
func Check() (int64, error) {
	path, err := DB()
	if err != nil {
		return 0, err
	}
	w := os.Stdout
	i, err1 := os.Stat(path)
	if os.IsNotExist(err1) {
		printer.StderrCR(ErrNotFound)
		printf(w, "\n%s\nThe database will be located at: %s\n", NotFound, path)
		return 0, ErrNotFound // 0
	} else if err1 != nil {
		return 0, err1
	}
	if i.Size() == 0 {
		printer.StderrCR(ErrZeroByte)
		s := "This error occurs when dupers cannot save any data to the file system."
		printf(w, "\n%s\nThe database is located at: %s\n", s, path)
		return 0, ErrZeroByte // 1
	}
	return i.Size(), nil
}

// Exist returns an error if the bucket does not exists in the database.
func Exist(db *bolt.DB, bucket string) error {
	if db == nil {
		return bberr.ErrDatabaseNotOpen
	}
	return db.View(func(tx *bolt.Tx) error {
		b := tx.Bucket([]byte(bucket))
		if b == nil {
			return bberr.ErrBucketNotFound
		}
		return nil
	})
}

// Clean the stale items from database buckets.
// Stale items are file pointers that no longer exist on the host file system.
func Clean(db *bolt.DB, quiet, debug bool, buckets ...string) error {
	if db == nil {
		return bberr.ErrDatabaseNotOpen
	}
	cleanDebug(debug, buckets)

	printer.Debug(debug, fmt.Sprintf("cleaner of buckets: %s", buckets))
	cleaned, err := cleaner(db, debug, buckets)
	if err != nil {
		return err
	}

	cnt, errs, finds := 0, 0, 0
	total, err := bucket.Total(db, cleaned)
	if err != nil {
		return err
	}

	for _, name := range cleaned {
		cnt, errs, finds, err = cleanBucket(db, name, cnt, errs, finds, total, quiet, debug)
		if err != nil {
			return err
		}
	}

	return handleCleanResult(quiet, debug, len(cleaned), errs, finds)
}

// cleanBucket handles the cleaning process for a single bucket.
func cleanBucket(db *bolt.DB, name string, cnt, errs, finds, total int, quiet, debug bool) (int, int, int, error) {
	var abs string
	var cont bool

	// Parse the bucket
	parser := bucket.Parser{
		Name:  name,
		Items: cnt,
		Errs:  errs,
		Debug: debug,
	}
	cnt, errs, abs, cont = parser.Parse(db)

	if cont {
		// Bucket directory doesn't exist, remove the entire bucket
		return removeEmptyBucket(db, name, cnt, errs, finds, debug)
	}

	// Clean the bucket
	cleaner := bucket.Cleaner{
		Name:  abs,
		Debug: debug,
		Quiet: quiet,
		Items: cnt,
		Total: total,
		Finds: finds,
		Errs:  errs,
	}
	cnt, finds, errs, err := cleaner.Clean(db)
	if err != nil {
		return cnt, errs, finds, err
	}

	// Check if bucket is empty after cleaning and remove it
	return checkAndRemoveEmptyBucket(db, abs, cnt, errs, finds, debug)
}

// removeEmptyBucket removes a bucket that doesn't exist on the filesystem.
func removeEmptyBucket(db *bolt.DB, name string, cnt, errs, finds int, debug bool) (int, int, int, error) {
	err := db.Update(func(tx *bolt.Tx) error {
		return tx.DeleteBucket([]byte(name))
	})
	if err != nil {
		printer.Debug(debug, fmt.Sprintf("failed to remove bucket %s: %v", name, err))
		return cnt, errs + 1, finds, nil
	}
	printer.Debug(debug, "removed empty bucket: "+name)
	return cnt, errs, finds + 1, nil
}

// checkAndRemoveEmptyBucket checks if a bucket is empty and removes it if so.
func checkAndRemoveEmptyBucket(db *bolt.DB, abs string, cnt, errs, finds int, debug bool) (int, int, int, error) {
	var itemCount int
	err := db.View(func(tx *bolt.Tx) error {
		b := tx.Bucket([]byte(abs))
		if b != nil {
			var err error
			itemCount, err = countBucketItems(b)
			if err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return cnt, errs + 1, finds, nil //nolint:nilerr
	}

	if itemCount == 0 {
		return removeEmptyBucket(db, abs, cnt, errs, finds, debug)
	}

	return cnt, errs, finds, nil
}

// countBucketItems counts the number of items in a bucket.
func countBucketItems(b *bolt.Bucket) (int, error) {
	itemCount := 0
	err := b.ForEach(func(k, v []byte) error {
		itemCount++
		return nil
	})
	return itemCount, err
}

// handleCleanResult handles the final result of the cleaning process.
func handleCleanResult(quiet, debug bool, totalBuckets, errs, finds int) error {
	if quiet {
		return nil
	}
	if totalBuckets == errs {
		return nil
	}

	w := os.Stdout
	if debug && finds == 0 {
		printl(w, "")
		return ErrNoClean
	}
	if finds > 0 {
		printf(w, "\rThe database removed %d stale items\n", finds)
		return nil
	}
	printl(w, "")
	return nil
}

func cleanDebug(debug bool, buckets []string) {
	if !debug {
		return
	}
	printer.Debug(true, "running database clean")
	printer.Debug(true, "list of buckets:")
	printer.Debug(true, strings.Join(buckets, "\n"))
}

func cleaner(db *bolt.DB, debug bool, buckets []string) ([]string, error) {
	if db == nil {
		return nil, bberr.ErrDatabaseNotOpen
	}
	if len(buckets) > 0 {
		return buckets, nil
	}

	printer.Debug(debug, "fetching all buckets")
	all, err := All(db)
	if err != nil {
		return nil, err
	}
	if len(all) == 0 {
		return nil, ErrEmpty
	}
	return all, nil
}

// Compact the database by reclaiming internal space.
func Compact(db *bolt.DB, debug bool) (err error) { //nolint:funlen
	if db == nil {
		return bberr.ErrDatabaseNotOpen
	}
	printer.Debug(debug, "running database compact")

	defer func() {
		if cErr := db.Close(); cErr != nil {
			err = errors.Join(err, fmt.Errorf("compact database: %w", ErrClose))
		}
	}()

	// make a temporary database in the same directory so os.Rename is atomic
	path := db.Path()
	f, err := os.CreateTemp(filepath.Dir(path), "dupers-*.db")
	if err != nil {
		return err
	}
	tmpPath := f.Name()
	if err := f.Close(); err != nil {
		_ = os.Remove(tmpPath)
		return fmt.Errorf("temporary database: %w", ErrClose)
	}
	defer func() {
		_ = os.Remove(tmpPath)
	}()

	// open target database
	target, err := bolt.Open(tmpPath, PrivateFile, write())
	if err != nil {
		return fmt.Errorf("%w: open %s", err, tmpPath)
	}
	defer func() {
		// ensure target DB is always closed
		if cErr := target.Close(); cErr != nil {
			err = errors.Join(err, fmt.Errorf("target database: %w", ErrClose))
		}
	}()

	printer.Debug(debug, "opened replacement database: "+tmpPath)

	// compress and copy the results to the temporary database
	printer.Debug(debug, "compress and copy databases")
	if err := bolt.Compact(target, db, 0); err != nil {
		return fmt.Errorf("%w: compact %s", err, tmpPath)
	}

	if debug {
		statSrc, err := os.Stat(path)
		if err != nil {
			return err
		}
		statDst, err := os.Stat(tmpPath)
		if err != nil {
			return err
		}
		s1 := fmt.Sprintf("original database: %d bytes, %s", statSrc.Size(), statSrc.Name())
		s2 := fmt.Sprintf("new database:      %d bytes, %s", statDst.Size(), statDst.Name())
		printer.Debug(debug, s1)
		printer.Debug(debug, s2)
	}

	if err := target.Close(); err != nil {
		return fmt.Errorf("target database: %w", ErrClose)
	}
	if err := db.Close(); err != nil {
		return fmt.Errorf("compact database: %w", ErrClose)
	}
	// swap the compacted file into place atomically so a crash or full disk
	// mid-copy cannot leave the live database truncated or half-written.
	if err := os.Rename(tmpPath, path); err != nil {
		return err
	}
	printer.Debug(debug, "replaced database: "+path)
	return nil
}

// Compare finds exact matches of the string contained within the stored filenames and paths.
func Compare(db *bolt.DB, s string, buckets ...string) (*Matches, error) {
	const ignoreCase, pathBase = false, false
	return compare(db, ignoreCase, pathBase, []byte(s), buckets...)
}

// CompareBase finds exact matches of the string contained within the stored filenames.
func CompareBase(db *bolt.DB, s string, buckets ...string) (*Matches, error) {
	const ignoreCase, pathBase = false, true
	return compare(db, ignoreCase, pathBase, []byte(s), buckets...)
}

// CompareBaseNoCase finds case insensitive matches of the string contained within the stored filenames.
func CompareBaseNoCase(db *bolt.DB, s string, buckets ...string) (*Matches, error) {
	const ignoreCase, pathBase = true, true
	return compare(db, ignoreCase, pathBase, []byte(s), buckets...)
}

// CompareNoCase finds case insensitive matches of the string contained within the stored filenames and paths.
func CompareNoCase(db *bolt.DB, s string, buckets ...string) (*Matches, error) {
	const ignoreCase, pathBase = true, false
	return compare(db, ignoreCase, pathBase, []byte(s), buckets...)
}

func compare(db *bolt.DB, ignoreCase, pathBase bool, term []byte, buckets ...string) (*Matches, error) {
	if db == nil {
		return nil, bberr.ErrDatabaseNotOpen
	}
	if len(term) == 0 {
		return nil, ErrNoTerm
	}
	checked, err := checker(db, buckets)
	if err != nil {
		return nil, err
	}
	finds := make(Matches)
	for _, bucket := range checked {
		abs, err := AbsB(bucket)
		if err != nil {
			return nil, err
		}
		err = db.View(func(tx *bolt.Tx) error {
			b := tx.Bucket(abs)
			if b == nil {
				return bberr.ErrBucketNotFound
			}
			s := term
			if ignoreCase {
				s = bytes.ToLower(term)
			}
			err = b.ForEach(func(key, _ []byte) error {
				k := compareKey(key, ignoreCase)
				if pathBase {
					k = []byte(filepath.Base(string(k)))
					if bytes.Contains(k, s) {
						finds[Filepath(key)] = Bucket(bucket)
					}
					return nil
				}
				if bytes.Contains(k, s) {
					finds[Filepath(key)] = Bucket(bucket)
				}
				return nil
			})
			return err
		})
		if err != nil {
			if errors.Is(err, bberr.ErrBucketNotFound) {
				const format = "%w: '%s'"
				return nil, fmt.Errorf(format, err, abs)
			}
			return nil, err
		}
	}
	return &finds, nil
}

func checker(db *bolt.DB, buckets []string) ([]string, error) {
	if db == nil {
		return nil, bberr.ErrDatabaseNotOpen
	}
	if len(buckets) != 0 {
		return buckets, nil
	}
	all, err := All(db)
	if err != nil {
		return nil, err
	}
	if len(all) == 0 {
		return nil, ErrEmpty
	}
	return all, nil
}

func compareKey(key []byte, ignoreCase bool) []byte {
	k := key
	if ignoreCase {
		k = bytes.ToLower(key)
	}
	return k
}

// Count the number of records in the named bucket.
func Count(db *bolt.DB, name string) (int, error) {
	if db == nil {
		return 0, bberr.ErrDatabaseNotOpen
	}
	return bucket.Count(db, name)
}

// DB returns the absolute path of the database.
func DB() (string, error) {
	dir, err := os.UserConfigDir()
	if err != nil {
		dir, err = os.UserHomeDir()
		if err != nil {
			return "", err
		}
	}
	dir = filepath.Join(dir, subdir)
	// create database directory if it doesn't exist
	if _, err = os.Stat(dir); os.IsNotExist(err) {
		if errMk := os.MkdirAll(dir, PrivateDir); errMk != nil {
			const format = "cannot create database directory: %w: %s"
			return "", fmt.Errorf(format, errMk, dir)
		}
	}
	// create a new database if it doesn't exist, this prevents
	// posix system returning the error a "bad file descriptor" when reading
	path := filepath.Join(dir, boltName)
	stat, errp := os.Stat(path)
	if os.IsNotExist(errp) {
		if err := Create(path); err != nil {
			return "", err
		}
		return path, nil
	}
	if errp != nil {
		return "", errp
	}
	// recreate an empty database if it is a zero byte file
	if stat.Size() == 0 {
		if err := os.Remove(path); err != nil {
			return "", err
		}
		if err := Create(path); err != nil {
			return "", err
		}
	}
	return path, nil
}

// Create a new database at the given path.
func Create(path string) (err error) {
	db, err := bolt.Open(path, PrivateFile, write())
	if err != nil {
		const format = "could not create a new database: %w: %s"
		return fmt.Errorf(format, err, path)
	}
	defer func() {
		if cErr := db.Close(); cErr != nil {
			err = errors.Join(err, fmt.Errorf("cannot close the new database: %w", ErrClose))
		}
	}()
	return nil
}

func infoPath(db *bolt.DB) (string, error) {
	if path := db.Path(); path != "" {
		return path, nil
	}
	return DB()
}

// Info returns a printout of the buckets and their statistics.
func Info(db *bolt.DB) (string, error) {
	if db == nil {
		return "", bberr.ErrDatabaseNotOpen
	}
	path, err := infoPath(db)
	if err != nil {
		return "", err
	}
	var b bytes.Buffer
	w := new(tabwriter.Writer)
	w.Init(&b, 0, tabWidth, 0, '\t', 0)
	printf(w, "\tLocation:\t%s", path)
	printl(w)
	stat, err := os.Stat(path)
	if err != nil {
		if os.IsNotExist(err) {
			printf(w, "\n%s\n", NotFound)
			err = ErrNotFound
		}
		if err := w.Flush(); err != nil {
			return b.String(), err
		}
		return b.String(), err
	}
	printf(w, "\tModified:\t%s", stat.ModTime().Local().Format("Jan 2 15:04:05")) //nolint:gosmopolitan
	printl(w)
	printf(w, "\tFile:\t%s",
		color.Primary.Sprint(humanize.Bytes(safesize(stat.Size()))))
	if runtime.GOOS != winOS {
		printf(w, " (%v)", stat.Mode())
	}
	printl(w)
	var bucketsB uint64
	w, bucketsB, err = info(db, w)
	if err != nil {
		printl(w)
		printf(w, "\tDatabase error:\t%s", err.Error())
		printl(w)
	}
	const oneAndAHalf, oneMB = 1.5, 1_000_000
	dbSize := stat.Size()
	tooBig := int64(float64(bucketsB) * oneAndAHalf)
	if dbSize > oneMB && dbSize > tooBig {
		printl(w)
		printl(w, color.Notice.Sprint("To reduce the size of the database:"))
		printl(w, color.Debug.Sprint("dupers backup && dupers clean"))
	}
	if err := w.Flush(); err != nil {
		return b.String(), err
	}
	return b.String(), nil
}

func safesize(i int64) uint64 {
	if i < 0 {
		return 0
	}
	return uint64(i)
}

func writable(db *bolt.DB, w *tabwriter.Writer) *tabwriter.Writer {
	ro := color.Green.Sprint("OK")
	if db.IsReadOnly() {
		ro = color.Danger.Sprint("NO")
	}
	printf(w, "\tWritable:\t%s", ro)
	printl(w)
	return w
}

func info(db *bolt.DB, w *tabwriter.Writer) (*tabwriter.Writer, uint64, error) {
	if db == nil {
		return nil, 0, bberr.ErrDatabaseNotOpen
	}
	type (
		vals struct {
			items int
			size  string
		}
		item map[string]vals
	)
	w = writable(db, w)
	items, cnt, sizes := make(item), 0, uint64(0)
	if err := db.View(func(tx *bolt.Tx) error {
		return tx.ForEach(func(name []byte, b *bolt.Bucket) error {
			v := tx.Bucket(name)
			if v == nil {
				return fmt.Errorf("%w: %s", bberr.ErrBucketNotFound, string(name))
			}
			cnt++

			// Calculate bucket size by summing up key+value sizes
			var bucketSize uint64
			itemCount := 0
			err := v.ForEach(func(k, val []byte) error {
				bucketSize += uint64(len(k)) + uint64(len(val))
				itemCount++
				return nil
			})
			if err != nil {
				return err
			}

			sizes += bucketSize
			items[string(name)] = vals{itemCount, humanize.Bytes(bucketSize)}
			return nil
		})
	}); err != nil {
		return nil, 0, err
	}
	printf(w, "Buckets:        %s", color.Primary.Sprint(cnt))
	printl(w)
	printl(w)
	if cnt == 0 {
		// exit when no buckets exist
		return w, sizes, nil
	}
	tab := tabwriter.NewWriter(w, 0, 0, tabPadding, ' ', tabwriter.AlignRight)
	printf(tab, "Items\tSize\t\tBucket %s",
		color.Secondary.Sprint("(absolute path)"))
	printl(tab)
	p := message.NewPrinter(language.English)
	for i, b := range items {
		_, _ = p.Fprintf(tab, "%d\t%s\t\t%v", number.Decimal(b.items), b.size, i)
		printl(tab)
	}
	if err := tab.Flush(); err != nil {
		return w, 0, err
	}
	return w, sizes, nil
}

// List returns the filepaths and SHA256 checksums stored in the bucket.
func List(db *bolt.DB, bucket string) (Lists, error) {
	if db == nil {
		return nil, bberr.ErrDatabaseNotOpen
	}
	lists := make(Lists)
	if err := db.View(func(tx *bolt.Tx) error {
		b := tx.Bucket([]byte(bucket))
		if b == nil {
			return bberr.ErrBucketNotFound
		}
		err := b.ForEach(func(k, v []byte) error {
			// make a new zeroed array per entry, so empty or corrpt values
			// never inherit the leftover bytes from the previous hashes.
			var h [32]byte
			copy(h[:], v)
			lists[Filepath(k)] = h
			return nil
		})
		return err
	}); err != nil {
		return nil, err
	}
	return lists, nil
}

// Rename the named bucket in the database to use a new, target directory path.
func Rename(db *bolt.DB, name, target string) error {
	if db == nil {
		return bberr.ErrDatabaseNotOpen
	}
	if name == target {
		return ErrSameName
	}
	return db.Update(func(tx *bolt.Tx) error {
		b := tx.Bucket([]byte(name))
		if b == nil {
			return bberr.ErrBucketNotFound
		}
		ren, errRen := tx.CreateBucket([]byte(target))
		if errRen != nil {
			return errRen
		}
		if errPut := b.ForEach(func(k, v []byte) error {
			return ren.Put(k, v)
		}); errPut != nil {
			return errPut
		}
		return tx.DeleteBucket([]byte(name))
	})
}

// Remove the named bucket from the database.
func Remove(db *bolt.DB, name string) error {
	if db == nil {
		return bberr.ErrDatabaseNotOpen
	}
	return db.Update(func(tx *bolt.Tx) error {
		if b := tx.Bucket([]byte(name)); b == nil {
			return bberr.ErrBucketNotFound
		}
		return tx.DeleteBucket([]byte(name))
	})
}
