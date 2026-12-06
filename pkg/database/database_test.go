package database_test

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/bengarrett/dupers/internal/mock"
	"github.com/bengarrett/dupers/pkg/database"
	"github.com/nalgeon/be"
	bolt "go.etcd.io/bbolt"
)

func TestAll(t *testing.T) {
	_, err := database.All(nil)
	be.Err(t, err)

	db, _ := mock.Database(t)
	defer db.Close()

	all, err := database.All(db)
	be.Err(t, err, nil)
	be.Equal(t, len(all), 2)
}

func TestExist(t *testing.T) {
	be.Err(t, database.Exist(nil, "any"))

	db, _ := mock.Database(t)
	defer db.Close()

	bucket1, err := mock.Bucket(t, 1)
	be.Err(t, err, nil)
	be.Err(t, database.Exist(db, bucket1), nil)
	be.Err(t, database.Exist(db, "nonexistent-bucket"))
}

func TestCount(t *testing.T) {
	_, err := database.Count(nil, "any")
	be.Err(t, err)

	db, _ := mock.Database(t)
	defer db.Close()

	bucket1, err := mock.Bucket(t, 1)
	be.Err(t, err, nil)
	n, err := database.Count(db, bucket1)
	be.Err(t, err, nil)
	be.Equal(t, n, 3)

	bucket2, err := mock.Bucket(t, 2)
	be.Err(t, err, nil)
	n, err = database.Count(db, bucket2)
	be.Err(t, err, nil)
	be.Equal(t, n, 0)
}

func TestList(t *testing.T) {
	_, err := database.List(nil, "any")
	be.Err(t, err)

	db, _ := mock.Database(t)
	defer db.Close()

	_, err = database.List(db, "nonexistent-bucket")
	be.Err(t, err)

	bucket1, err := mock.Bucket(t, 1)
	be.Err(t, err, nil)
	list, err := database.List(db, bucket1)
	be.Err(t, err, nil)
	be.Equal(t, len(list), 3)
}

func TestCompare(t *testing.T) {
	_, err := database.Compare(nil, "foo")
	be.Err(t, err)

	db, _ := mock.Database(t)
	defer db.Close()

	_, err = database.Compare(db, "")
	be.Err(t, err, database.ErrNoTerm)

	matches, err := database.Compare(db, "0vlLaUEvzAWP")
	be.Err(t, err, nil)
	be.Equal(t, len(*matches), 1)

	matches, err = database.CompareNoCase(db, "0vllauevzawp")
	be.Err(t, err, nil)
	be.Equal(t, len(*matches), 1)

	matches, err = database.CompareBase(db, "3a9dnxgSVEnJ")
	be.Err(t, err, nil)
	be.Equal(t, len(*matches), 1)

	matches, err = database.CompareBaseNoCase(db, "3a9dnxgsvenj")
	be.Err(t, err, nil)
	be.Equal(t, len(*matches), 1)
}

func TestRename(t *testing.T) {
	be.Err(t, database.Rename(nil, "a", "b"))

	db, _ := mock.Database(t)
	defer db.Close()

	be.Err(t, database.Rename(db, "same", "same"), database.ErrSameName)
	be.Err(t, database.Rename(db, "missing", "target"))

	bucket1, err := mock.Bucket(t, 1)
	be.Err(t, err, nil)
	target := filepath.Join(t.TempDir(), "renamed-bucket")
	be.Err(t, database.Rename(db, bucket1, target), nil)
	be.Err(t, database.Exist(db, bucket1))
	be.Err(t, database.Exist(db, target), nil)

	n, err := database.Count(db, target)
	be.Err(t, err, nil)
	be.Equal(t, n, 3)
}

func TestRemove(t *testing.T) {
	be.Err(t, database.Remove(nil, "any"))

	db, _ := mock.Database(t)
	defer db.Close()

	be.Err(t, database.Remove(db, "missing"))

	bucket2, err := mock.Bucket(t, 2)
	be.Err(t, err, nil)
	be.Err(t, database.Remove(db, bucket2), nil)
	be.Err(t, database.Exist(db, bucket2))
}

func TestCompact(t *testing.T) {
	be.Err(t, database.Compact(nil, false))

	db, path := mock.Database(t)
	be.Err(t, database.Compact(db, false), nil)

	reopened, _ := mock.Open(t, path)
	defer reopened.Close()
	all, err := database.All(reopened)
	be.Err(t, err, nil)
	be.Equal(t, len(all), 2)
}

func TestImport(t *testing.T) {
	_, err := database.Import(nil, "b", nil)
	be.Err(t, err)

	db, _ := mock.Database(t)
	defer db.Close()

	_, err = database.Import(db, "b", nil)
	be.Err(t, err, database.ErrImportList)

	items := database.Lists{
		"/tmp/a": [32]byte{1},
		"/tmp/b": [32]byte{2},
	}
	n, err := database.Import(db, "imported", &items)
	be.Err(t, err, nil)
	be.Equal(t, n, 2)

	cnt, err := database.Count(db, "imported")
	be.Err(t, err, nil)
	be.Equal(t, cnt, 2)
}

func TestCopyFile(t *testing.T) {
	_, err := database.CopyFile("", "dest")
	be.Err(t, err, database.ErrNoFilename)

	_, err = database.CopyFile("src", "")
	be.Err(t, err, database.ErrNoDest)

	tmp := t.TempDir()
	root, err := os.OpenRoot(tmp)
	be.Err(t, err, nil)
	defer root.Close()
	be.Err(t, root.WriteFile("src.txt", []byte("hello dupers"), mock.PrivateFile), nil)

	src := filepath.Join(tmp, "src.txt")
	dst := filepath.Join(tmp, "dst.txt")
	n, err := database.CopyFile(src, dst)
	be.Err(t, err, nil)
	be.Equal(t, n, int64(12))

	got, err := root.ReadFile("dst.txt")
	be.Err(t, err, nil)
	be.Equal(t, string(got), "hello dupers")
}

func TestScanner(t *testing.T) {
	_, _, err := database.Scanner(nil)
	be.Err(t, err)

	f, err := os.Open(mock.CSV(t))
	be.Err(t, err, nil)
	defer f.Close()

	bucket, list, err := database.Scanner(f)
	be.Err(t, err, nil)
	be.True(t, bucket != "")
	be.True(t, len(*list) > 0)
}

func TestListShortValue(t *testing.T) {
	db, err := bolt.Open(filepath.Join(t.TempDir(), "test.db"), mock.PrivateFile, nil)
	be.Err(t, err, nil)
	defer db.Close()

	var fullHash [32]byte
	for i := range fullHash {
		fullHash[i] = byte(i + 1)
	}

	err = db.Update(func(tx *bolt.Tx) error {
		b, err := tx.CreateBucket([]byte("test-bucket"))
		if err != nil {
			return err
		}
		if err := b.Put([]byte("a.txt"), fullHash[:]); err != nil {
			return err
		}
		return b.Put([]byte("b.txt"), nil)
	})
	be.Err(t, err, nil)

	items, err := database.List(db, "test-bucket")
	be.Err(t, err, nil)
	be.Equal(t, items["a.txt"], fullHash)
	be.Equal(t, items["b.txt"], [32]byte{})
}
