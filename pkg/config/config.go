// Package config manages persistent user preferences for dupers.
//
// © Ben Garrett https://github.com/bengarrett/dupers
package config

import (
	"encoding/json"
	"os"
	"path/filepath"
)

const (
	subdir      = "dupers"
	filename    = "config.json"
	privateDir  = 0o750
	privateFile = 0o600
)

// Settings holds user preferences stored in config.json.
type Settings struct {
	DefaultTUI bool `json:"defaultTui"`
	FastDupe   bool `json:"fastDupe"`
}

// Default returns the default Settings used when config.json is missing or invalid.
func Default() Settings {
	return Settings{
		DefaultTUI: false,
		FastDupe:   true,
	}
}

func configDir() (string, error) {
	dir, err := os.UserConfigDir()
	if err != nil {
		dir, err = os.UserHomeDir()
		if err != nil {
			return "", err
		}
	}
	return filepath.Join(dir, subdir), nil
}

// Path returns the full path to the dupers config.json file.
func Path() (string, error) {
	dir, err := configDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, filename), nil
}

// Load reads Settings from config.json. If the file is missing, unreadable,
// or contains invalid JSON, Load silently returns Default.
func Load() Settings {
	s := Default()
	dir, err := configDir()
	if err != nil {
		return s
	}
	r, err := os.OpenRoot(dir)
	if err != nil {
		return s
	}
	defer func() { _ = r.Close() }()

	data, err := r.ReadFile(filename)
	if err != nil {
		return s
	}
	if err := json.Unmarshal(data, &s); err != nil {
		return Default()
	}
	return s
}

// Save writes Settings to config.json, creating the config directory if needed.
func Save(s Settings) error {
	dir, err := configDir()
	if err != nil {
		return err
	}
	if err := os.MkdirAll(dir, privateDir); err != nil {
		return err
	}
	data, err := json.MarshalIndent(s, "", "  ")
	if err != nil {
		return err
	}
	data = append(data, '\n')
	r, err := os.OpenRoot(dir)
	if err != nil {
		return err
	}
	defer func() { _ = r.Close() }()
	const tmpName = filename + ".tmp"
	if err := r.WriteFile(tmpName, data, privateFile); err != nil {
		return err
	}
	if err := r.Rename(tmpName, filename); err != nil {
		_ = r.Remove(tmpName)
		return err
	}
	return nil
}
