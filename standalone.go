//go:build !homebrew

package main

import (
	"os"
	"path/filepath"
)

func unpack() (string, func(), error) {
	exe, err := os.Executable()
	return filepath.Dir(exe), func() {}, err
}
