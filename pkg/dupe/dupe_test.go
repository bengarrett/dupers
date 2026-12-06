// © Ben Garrett https://github.com/bengarrett/dupers
package dupe_test

import (
	"bytes"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/bengarrett/dupers/internal/mock"
	"github.com/bengarrett/dupers/pkg/database"
	"github.com/bengarrett/dupers/pkg/dupe"
	"github.com/bengarrett/dupers/pkg/dupe/parse"
	"github.com/gookit/color"
	"github.com/nalgeon/be"
	bolt "go.etcd.io/bbolt"
)

func TestConfig_Print(t *testing.T) {
	item1 := mock.Item(t, 1)
	item2 := mock.Item(t, 2)
	var c dupe.Config
	c.Sources = []string{item1, item2}
	sum, err := parse.Read(item1)
	be.Err(t, err, nil)
	c.Compare = make(parse.Checksums)
	c.Compare[sum] = item1
	s, err := c.Print()
	be.Err(t, err, nil)
	ok := strings.Contains(s, "No duplicate files found")
	be.True(t, ok)
}

func copyfile(t *testing.T, i int) string {
	t.Helper()
	item := mock.Item(t, i)
	tmpdir := t.TempDir()
	dest := filepath.Join(tmpdir, "configremovefile")
	b, err := database.CopyFile(item, dest)
	be.Err(t, err, nil)
	const written = int64(20)
	be.Equal(t, b, written)
	return dest
}

func TestConfig_Remove(t *testing.T) {
	color.Enable = false
	c := dupe.Config{Test: true}
	// remove nothing
	s, err := c.DelDupeFiles()
	be.Err(t, err, nil)
	ok := strings.Contains(s, "No duplicate files to remove")
	be.True(t, ok)
	// copy file
	dest := copyfile(t, 1)
	defer os.Remove(dest)
	// setup mock sources
	c.Sources = append(c.Sources, dest)
	sum, err := parse.Read(dest)
	be.Err(t, err, nil)
	c.Compare = make(parse.Checksums)
	c.Compare[sum] = dest
	// test remove
	s, err = c.DelDupeFiles()
	be.Err(t, err, nil)
	ok = strings.Contains(s, "removed:")
	be.True(t, ok)
}

func TestConfig_Clean(t *testing.T) {
	c := dupe.Config{Test: true}
	var b bytes.Buffer
	err := c.DelEmptyDirs(&b)
	be.Err(t, err, nil)
	// copy file
	dest := copyfile(t, 1)
	defer os.Remove(dest)
	// make empty dir
	tmp := t.TempDir()
	be.Err(t, err, nil)
	err = c.SetSource(tmp)
	be.Err(t, err, nil)
	err = os.MkdirAll(filepath.Join(tmp, "config-clean-empty-dir"), mock.PrivateDir)
	be.Err(t, err, nil)
	err = c.DelEmptyDirs(&b)
	be.Err(t, err, nil)
}

func TestConfig_Status(t *testing.T) {
	c := dupe.Config{Test: true}
	const testVal = 321
	c.Files = testVal
	s := c.Status()
	ok := strings.Contains(s, fmt.Sprintf("Scanned %d files", testVal))
	be.True(t, ok)
}

func TestConfig_WalkDirs(t *testing.T) {
	c := dupe.Config{Test: true, Debug: true}
	bucket1, err := mock.Bucket(t, 1)
	be.Err(t, err, nil)
	db, _ := mock.Database(t)
	defer db.Close()
	err = c.SetBuckets(bucket1)
	be.Err(t, err, nil)
	err = c.WalkDirs(db)
	be.Err(t, err, nil)
}

func TestConfig_WalkDir(t *testing.T) {
	c := dupe.Config{Test: true, Debug: false}
	bucket1, err := mock.Bucket(t, 1)
	be.Err(t, err, nil)
	item1 := mock.Item(t, 1)
	db, _ := mock.Database(t)
	defer db.Close()
	err = c.WalkDir(db, "")
	be.Err(t, err)
	err = c.WalkDir(db, parse.Bucket(item1))
	be.Err(t, err, nil)
	err = c.WalkDir(db, parse.Bucket(bucket1))
	be.Err(t, err, nil)
}

func TestConfig_WalkSource(t *testing.T) {
	c := dupe.Config{}
	bucket2, err := mock.Bucket(t, 2)
	be.Err(t, err, nil)
	err = c.WalkSource()
	be.Err(t, err)
	err = c.SetSource(bucket2)
	be.Err(t, err, nil)
	err = c.WalkSource()
	be.Err(t, err, nil)
}

func TestPrintWalk(t *testing.T) {
	c := dupe.Config{Test: false, Quiet: false, Debug: false}
	s := dupe.PrintWalk(false, &c)
	be.Equal(t, s, "")
	c.Files = 15
	s = dupe.PrintWalk(false, &c)
	ok := strings.Contains(s, "Scanning 15 files")
	be.True(t, ok)
	const lookup = true
	s = dupe.PrintWalk(lookup, &c)
	ok = strings.Contains(s, "Looking up 15 items")
	be.True(t, ok)
	c.Quiet = true
	s = dupe.PrintWalk(lookup, &c)
	be.Equal(t, s, "")
}

func TestRemovers(t *testing.T) {
	tmpDir := t.TempDir()
	count := mock.RemoveTmp(t, tmpDir)
	be.Equal(t, count, 0)
	bucket1, err := mock.Bucket(t, 1)
	be.Err(t, err, nil)
	be.True(t, bucket1 != "")
	path := mock.Mirror(t)
	c := dupe.Config{Test: true, Quiet: false, Debug: false}
	err = c.SetSource(path)
	be.Err(t, err, nil)
	i := mock.SensenTmp(t, path)
	be.Equal(t, int64(20), i)
	paths, err := c.DelDirsExcept()
	be.Err(t, err, nil)
	be.Equal(t, len(paths), 0)
	removed := mock.RemoveTmp(t, path)
	const expected = 33
	be.Equal(t, removed, expected)
}

func TestChecksum(t *testing.T) {
	c := dupe.Config{Test: true, Quiet: false, Debug: false}
	bucket1, err := mock.Bucket(t, 1)
	be.Err(t, err, nil)
	db, _ := mock.Database(t)
	defer db.Close()
	item := mock.Item(t, 1)
	be.True(t, item != "")
	err = c.Checksum(nil, "", "")
	be.Err(t, err)
	err = c.Checksum(db, "", "")
	be.Err(t, err)
	err = c.Checksum(db, "", bucket1)
	be.Err(t, err)
	err = c.Checksum(db, "qwertyuiop", bucket1)
	be.Err(t, err)
	err = c.Checksum(db, item, bucket1)
	be.Err(t, err, nil)
}

func TestConfig_WalkArchiver(t *testing.T) {
	c := dupe.Config{Test: true, Quiet: false, Debug: false}
	bucket1, err := mock.Bucket(t, 1)
	be.Err(t, err, nil)
	db, _ := mock.Database(t)
	defer db.Close()
	err = c.WalkArchiver(nil, "")
	be.Err(t, err)
	err = c.WalkArchiver(db, "qwertyuiop")
	be.Err(t, err)
	err = c.WalkArchiver(db, parse.Bucket(bucket1))
	be.Err(t, err, nil)
}

func TestConfig_Writer(t *testing.T) {
	const s = "test config dwrite"
	var c dupe.Config
	var w bytes.Buffer
	c.Writer(&w, s)
	be.Equal(t, w.String(), "")
	c.Debug = true
	c.Writer(&w, s)
	ok := strings.Contains(w.String(), s)
	be.True(t, ok)
}

func TestConfig_StatSource(t *testing.T) {
	var c dupe.Config
	_, files, buckets, err := c.StatSource()
	be.Err(t, err)
	be.Equal(t, files, 0)
	be.Equal(t, buckets, 0)
	bucket1, err := mock.Bucket(t, 1)
	be.Err(t, err, nil)
	err = c.SetSource(bucket1)
	be.Err(t, err, nil)
	err = c.SetBuckets(bucket1)
	be.Err(t, err, nil)
	_, files, buckets, err = c.StatSource()
	be.Err(t, err, nil)
	const filesCount = 24
	be.Equal(t, files, filesCount)
	be.Equal(t, buckets, filesCount)
}

func TestMatch(t *testing.T) {
	s := dupe.Match("", "")
	be.Equal(t, s, "")
	const item = "some-pretend-file"
	tmpDir := t.TempDir()
	s = dupe.Match(tmpDir, item)
	ok := strings.Contains(s, item)
	be.True(t, ok)
	item1 := mock.Item(t, 1)
	s = dupe.Match(tmpDir, item1)
	ok = strings.Contains(s, item1)
	be.True(t, ok)
}

func TestSkipDir(t *testing.T) {
	tmpDir := t.TempDir()
	info, err := os.Stat(tmpDir)
	be.Err(t, err, nil)
	dir := fs.FileInfoToDirEntry(info)
	err = dupe.SkipFS(false, false, false, dir)
	be.Err(t, err, nil)
	skipDirs := []string{"node_modules", ".hidden", "__macosx"}
	for _, elem := range skipDirs {
		name := filepath.Join(tmpDir, elem)
		err = os.MkdirAll(name, mock.PrivateDir)
		be.Err(t, err, nil)
		defer os.Remove(name)
		info, err = os.Stat(name)
		be.Err(t, err, nil)
		dir = fs.FileInfoToDirEntry(info)
		err = dupe.SkipFS(false, false, false, dir)
		be.Err(t, err)
	}
}

func TestSkipFile(t *testing.T) {
	skipFiles := []string{".DS_STORE", "pagefile.sys", "thumbs.db"}
	for _, name := range skipFiles {
		b := dupe.SkipFile(name)
		be.True(t, b)
	}
}

func TestWalkDirSubdir(t *testing.T) {
	root := t.TempDir()
	r, err := os.OpenRoot(root)
	be.Err(t, err, nil)
	defer r.Close()

	be.Err(t, r.WriteFile(".DS_Store", []byte("junk"), mock.PrivateFile), nil)
	be.Err(t, r.WriteFile("zfile.txt", []byte("root file"), mock.PrivateFile), nil)
	be.Err(t, r.Mkdir("subdir", mock.PrivateDir), nil)
	be.Err(t, r.WriteFile(filepath.Join("subdir", "nested.txt"), []byte("nested file"), mock.PrivateFile), nil)
	be.Err(t, r.Mkdir(".git", mock.PrivateDir), nil)
	be.Err(t, r.WriteFile(filepath.Join(".git", "ignored.txt"), []byte("git file"), mock.PrivateFile), nil)

	dbPath := filepath.Join(t.TempDir(), "test.db")
	db, err := bolt.Open(dbPath, mock.PrivateFile, nil)
	be.Err(t, err, nil)
	defer db.Close()

	cfg := dupe.Config{Quiet: true}
	err = cfg.WalkDir(db, parse.Bucket(root))
	be.Err(t, err, nil)

	items, err := database.List(db, root)
	be.Err(t, err, nil)

	_, hasRootFile := items[database.Filepath(filepath.Join(root, "zfile.txt"))]
	_, hasNested := items[database.Filepath(filepath.Join(root, "subdir", "nested.txt"))]
	_, hasDSStore := items[database.Filepath(filepath.Join(root, ".DS_Store"))]
	_, hasGitFile := items[database.Filepath(filepath.Join(root, ".git", "ignored.txt"))]

	be.True(t, hasRootFile)
	be.True(t, hasNested)
	be.Equal(t, hasDSStore, false)
	be.Equal(t, hasGitFile, false)
}

func TestStatSource(t *testing.T) {
	srcDir := t.TempDir()
	srcRoot, err := os.OpenRoot(srcDir)
	be.Err(t, err, nil)
	defer srcRoot.Close()
	be.Err(t, srcRoot.WriteFile("a.txt", []byte("one"), mock.PrivateFile), nil)

	bucketDir := t.TempDir()
	bucketRoot, err := os.OpenRoot(bucketDir)
	be.Err(t, err, nil)
	defer bucketRoot.Close()
	be.Err(t, bucketRoot.WriteFile("b.txt", []byte("two"), mock.PrivateFile), nil)
	be.Err(t, bucketRoot.WriteFile("c.txt", []byte("three"), mock.PrivateFile), nil)

	cfg := dupe.Config{
		Sources: []string{srcDir},
		Buckets: []parse.Bucket{parse.Bucket(bucketDir)},
	}
	isDir, files, versus, err := cfg.StatSource()
	be.Err(t, err, nil)
	be.True(t, isDir)
	be.Equal(t, files, 1)
	be.Equal(t, versus, 2)
}

func TestChecksumMissingBucket(t *testing.T) {
	dir := t.TempDir()
	r, err := os.OpenRoot(dir)
	be.Err(t, err, nil)
	defer r.Close()
	be.Err(t, r.WriteFile("a.txt", []byte("hello"), mock.PrivateFile), nil)

	db, err := bolt.Open(filepath.Join(t.TempDir(), "test.db"), mock.PrivateFile, nil)
	be.Err(t, err, nil)
	defer db.Close()

	var cfg dupe.Config
	err = cfg.Checksum(db, filepath.Join(dir, "a.txt"), "missing-bucket")
	be.Err(t, err)
}

func TestWalkDirDebugErr(t *testing.T) {
	db, err := bolt.Open(filepath.Join(t.TempDir(), "test.db"), mock.PrivateFile, nil)
	be.Err(t, err, nil)
	defer db.Close()

	cfg := dupe.Config{Debug: true, Quiet: true}
	err = cfg.WalkDir(db, parse.Bucket(filepath.Join(t.TempDir(), "missing")))
	be.Err(t, err)
}

func TestWalkDirsInitCompares(t *testing.T) {
	bucketDir := t.TempDir()
	r, err := os.OpenRoot(bucketDir)
	be.Err(t, err, nil)
	defer r.Close()
	be.Err(t, r.WriteFile("existing.txt", []byte("already indexed"), mock.PrivateFile), nil)

	db, err := bolt.Open(filepath.Join(t.TempDir(), "test.db"), mock.PrivateFile, nil)
	be.Err(t, err, nil)
	defer db.Close()

	// Seed the database bucket first.
	seed := dupe.Config{Quiet: true}
	be.Err(t, seed.WalkDir(db, parse.Bucket(bucketDir)), nil)

	// Walking a second empty bucket with bucketDir in cfg.Buckets should populate Compare from bucketDir.
	emptyBucket := t.TempDir()
	cfg := dupe.Config{
		Quiet:   true,
		Buckets: []parse.Bucket{parse.Bucket(bucketDir)},
	}
	be.Err(t, cfg.WalkDir(db, parse.Bucket(emptyBucket)), nil)
	be.Equal(t, len(cfg.Compare), 1)
}
