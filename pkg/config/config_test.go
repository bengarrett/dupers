// © Ben Garrett https://github.com/bengarrett/dupers
package config_test

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/bengarrett/dupers/pkg/config"
	"github.com/nalgeon/be"
)

func TestLoadSave(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())

	// Missing file falls back to defaults.
	s := config.Load()
	be.Equal(t, s.DefaultTUI, false)
	be.Equal(t, s.FastDupe, true)

	// Save and reload.
	be.Err(t, config.Save(config.Settings{DefaultTUI: true, FastDupe: false}), nil)
	s = config.Load()
	be.Equal(t, s.DefaultTUI, true)
	be.Equal(t, s.FastDupe, false)

	// Restore and reload.
	be.Err(t, config.Save(config.Default()), nil)
	s = config.Load()
	be.Equal(t, s.DefaultTUI, false)
	be.Equal(t, s.FastDupe, true)
}

func TestLoadMalformed(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", tmp)

	dir := filepath.Join(tmp, "dupers")
	be.Err(t, os.MkdirAll(dir, 0o750), nil)
	root, err := os.OpenRoot(dir)
	be.Err(t, err, nil)
	defer root.Close()
	be.Err(t, root.WriteFile("config.json", []byte("{bad json"), 0o600), nil)

	be.Equal(t, config.Load().DefaultTUI, false)
}
