package database

import (
	"bufio"
	csvEnc "encoding/csv"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/bengarrett/dupers/internal/printer"
	"github.com/bengarrett/dupers/pkg/database/csv"
	"github.com/gookit/color"
	bolt "go.etcd.io/bbolt"
	bberr "go.etcd.io/bbolt/errors"
	"golang.org/x/text/language"
	"golang.org/x/text/message"
	"golang.org/x/text/number"
)

const (
	Timeout = 3 * time.Second // Timeout lock option for the Bolt database.
	loops   = 0
)

var (
	ErrImportList = errors.New("import list cannot be empty")
	ErrNoBucket   = errors.New("the named bucket cannot be empty")
	ErrNoDest     = errors.New("the destination path cannot be empty")
	ErrNoFilename = errors.New("the named file cannot be empty")
)

// Backup makes a copy of the database to the named location.
//
// Returned is the path to the database and the number of bytes copied.
func Backup() (string, int64, error) {
	src, err := DB()
	if err != nil {
		return "", 0, err
	}
	dir, err := Home()
	if err != nil {
		return "", 0, err
	}
	dest := filepath.Join(dir, backup())
	written, err := CopyFile(src, dest)
	if err != nil {
		return "", 0, err
	}
	return dest, written, nil
}

// BackupDB writes a consistent online backup of the open database to a timestamped file.
// Using tx.WriteTo avoids opening a second file handle, which fails with ERROR_LOCK_VIOLATION on Windows.
func BackupDB(db *bolt.DB) (string, int64, error) {
	if db == nil {
		return "", 0, bberr.ErrDatabaseNotOpen
	}
	dir, err := Home()
	if err != nil {
		return "", 0, err
	}
	name := backup()
	r, err := os.OpenRoot(dir)
	if err != nil {
		return "", 0, err
	}
	defer func() { _ = r.Close() }()
	bf, err := r.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, PrivateFile)
	if err != nil {
		return "", 0, err
	}
	var written int64
	err = db.View(func(tx *bolt.Tx) error {
		n, wErr := tx.WriteTo(bf)
		written = n
		return wErr
	})
	if cErr := bf.Close(); cErr != nil {
		err = errors.Join(err, cErr)
	}
	return filepath.Join(dir, name), written, err
}

// backup generates a time sensitive name for the backup file.
func backup() string {
	now, ext := time.Now().Format(backupTime), filepath.Ext(boltName)
	const format = "%s-backup-%s%s"
	return fmt.Sprintf(format, strings.TrimSuffix(boltName, ext), now, ext)
}

// CopyFile duplicates the named file to the destination filepath.
func CopyFile(name, dest string) (written int64, err error) { //nolint:nonamedreturns
	if name == "" {
		return 0, ErrNoFilename
	}
	if dest == "" {
		return 0, ErrNoDest
	}
	name = filepath.Clean(name)
	// read source
	f, err := os.Open(name)
	if err != nil {
		return 0, err
	}
	defer func() { _ = f.Close() }()
	// create backup file
	bf, err := os.Create(dest) //nolint:gosec
	if err != nil {
		return 0, err
	}
	defer func() {
		if cErr := bf.Close(); cErr != nil {
			err = errors.Join(err, fmt.Errorf("could not close: %s: %w", dest, cErr))
		}
	}()
	// duplicate data
	return io.Copy(bf, f)
}

// CSVExport saves the bucket data to an export csv file.
// The generated file is RFC 4180 compatible using comma-separated values.
func CSVExport(db *bolt.DB, bucket string) (string, error) {
	if db == nil {
		return "", bberr.ErrDatabaseNotOpen
	}
	dir, err := Home()
	if err != nil {
		return "", err
	}
	name := filepath.Join(dir, export())
	name = filepath.Clean(name)
	dest, err := os.Create(name)
	if err != nil {
		return "", err
	}
	defer func() { _ = dest.Close() }()

	meta := strings.Join([]string{"path", bucket}, "#")
	records := [][]string{
		{"sha256_sum", meta},
	}
	list, errLS := List(db, bucket)
	if errLS != nil {
		return "", errLS
	}
	for file, sum := range list {
		rel := trimPathPrefix(string(file), bucket)
		records = append(records, []string{hex.EncodeToString(sum[:]), rel})
	}
	w := csvEnc.NewWriter(dest)
	if err := w.WriteAll(records); err != nil {
		return "", err
	}
	return name, nil
}

func trimPathPrefix(path, prefix string) string {
	if runtime.GOOS == "windows" && len(path) >= len(prefix) && strings.EqualFold(path[:len(prefix)], prefix) {
		return path[len(prefix):]
	}
	return strings.TrimPrefix(path, prefix)
}

// export generates a time sensitive name for the export file.
func export() string {
	now, ext := time.Now().Format(backupTime), filepath.Ext(csvName)
	return fmt.Sprintf("%s-%s%s", strings.TrimSuffix(csvName, ext), now, ext)
}

// CSVImport reads the named csv export file and imports its content to the database.
func CSVImport(db *bolt.DB, name string, assumeYes bool) (int, error) {
	if db == nil {
		return 0, bberr.ErrDatabaseNotOpen
	}
	name = filepath.Clean(name)
	file, err := os.Open(name)
	if err != nil {
		return 0, err
	}
	defer func() {
		_ = file.Close()
	}()
	if err := csv.Checker(file); err != nil {
		return 0, err
	}
	name, lists, err := Scanner(file)
	if err != nil {
		return 0, err
	}
	items := len(*lists)
	w := os.Stdout
	p := message.NewPrinter(language.English)
	s := "\n"
	s += color.Secondary.Sprint("Found ") +
		color.Primary.Sprintf("%s valid items", p.Sprint(number.Decimal(items))) +
		color.Secondary.Sprint(" in the CSV file.")
	_, _ = fmt.Fprintln(w, s)
	s = color.Secondary.Sprint("These will be added to the bucket: ")
	s += color.Debug.Sprint(name)
	_, _ = fmt.Fprintln(w, s)
	return Import(db, Bucket(name), lists)
}

// Home returns the user's home directory.
// Or if that fails, returns the current working directory.
func Home() (string, error) {
	s, err := os.UserHomeDir()
	if err != nil {
		if s, err = os.Getwd(); err != nil {
			return "", err
		}
	}
	return s, err
}

// Import the list of data and save it to the database.
// If the named bucket does not exist, it is created.
//
// The returned int is the number of records imported.
func Import(db *bolt.DB, name Bucket, ls *Lists) (int, error) {
	if db == nil {
		return 0, bberr.ErrDatabaseNotOpen
	}
	if ls == nil {
		return 0, ErrImportList
	}
	const batchItems = 50000
	imported := 0
	items, total := 0, len(*ls)
	batch := make(Lists, batchItems)
	var err error
	for path, sum := range *ls {
		batch[path] = sum
		items++
		if items%batchItems == 0 {
			imported, err = batch.iterate(db, name, imported, total)
			if err != nil {
				return 0, err
			}
			batch = make(Lists, batchItems)
			continue
		}
	}
	if len(batch) > 0 {
		imported, err = batch.iterate(db, name, imported, total)
		if err != nil {
			return 0, err
		}
	}
	return imported, nil
}

func (batch Lists) iterate(db *bolt.DB, name Bucket, imported, total int) (int, error) {
	if db == nil {
		return 0, bberr.ErrDatabaseNotOpen
	}
	if err := db.Update(func(tx *bolt.Tx) error {
		b, err := tx.CreateBucketIfNotExists([]byte(name))
		if err != nil {
			return err
		}
		for path, sum := range batch {
			_, _ = fmt.Fprint(os.Stdout, printer.Status(imported, total, printer.Read))
			if err := b.Put([]byte(string(path)), sum[:]); err != nil {
				return err
			}
			imported++
		}
		return nil
	}); err != nil {
		return 0, err
	}
	return imported, nil
}

// OpenRead opens the Bolt database for reading.
func OpenRead() (*bolt.DB, error) {
	path, err := DB()
	if err != nil {
		return nil, err
	}
	db, err := bolt.Open(path, PrivateFile, read())
	if err != nil {
		return nil, err
	}
	return db, nil
}

// read bolt option to open in read only mode with a file lock timeout.
func read() *bolt.Options {
	return &bolt.Options{ //nolint:exhaustruct_v5
		Timeout:  Timeout,
		ReadOnly: true,
	}
}

// OpenWrite opens the Bolt database for writing and reading.
func OpenWrite() (*bolt.DB, error) {
	path, err := DB()
	if err != nil {
		return nil, err
	}
	db, err := bolt.Open(path, PrivateFile, write())
	if err != nil {
		return nil, err
	}
	return db, nil
}

// write bolt option to open in write mode with a file lock timeout.
func write() *bolt.Options {
	return &bolt.Options{ //nolint:exhaustruct_v5
		Timeout: Timeout,
	}
}

// Scanner reads the content of an export csv file.
// It returns the stored bucket and csv data as a List ready for import.
func Scanner(file *os.File) (string, *Lists, error) {
	if file == nil {
		return "", nil, csv.ErrFileNoDesc
	}
	const firstItem = 2
	scanner := bufio.NewScanner(file)
	scanner.Split(bufio.ScanLines)
	bucket, row := "", 0
	lists := make(Lists)

	for scanner.Scan() {
		row++
		line := scanner.Text()
		if row == 1 {
			if bucket = csv.Bucket(line); bucket == "" {
				return "", nil, fmt.Errorf("%w, invalid header: %s", csv.ErrImportFile, line)
			}

			continue
		}
		sum, key, err := csv.Import(line, bucket)
		if err != nil {
			if row == firstItem {
				return "", nil, err
			}

			continue
		}
		if loops != 0 && row > loops+1 {
			break
		}
		lists[Filepath(key)] = sum
	}
	if err := scanner.Err(); err != nil {
		return "", nil, fmt.Errorf("%w, scanning csv file problem: %s", err, file.Name())
	}
	return bucket, &lists, nil
}
