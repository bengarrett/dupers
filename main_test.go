// © Ben Garrett https://github.com/bengarrett/dupers

package main

import (
	"flag"
	"testing"

	"github.com/bengarrett/dupers/internal/mock"
	"github.com/bengarrett/dupers/pkg/cmd/task"
	"github.com/bengarrett/dupers/pkg/dupe"
	"github.com/nalgeon/be"
)

func TestTrailingGlobalFlag(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	db, _ := mock.Database(t)
	defer db.Close()

	orig := flag.CommandLine
	t.Cleanup(func() { flag.CommandLine = orig })
	flag.CommandLine = flag.NewFlagSet("dupers", flag.ContinueOnError)
	be.Err(t, flag.CommandLine.Parse([]string{"db", "-q"}), nil)

	args := stripGlobalFlags(flag.Args())
	be.Equal(t, len(args), 1)
	be.Equal(t, args[0], "db")

	cfg := dupe.Config{Quiet: true}
	err := task.Database(db, &cfg, args...)
	be.Err(t, err, nil)
}
