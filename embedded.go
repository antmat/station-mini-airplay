//go:build homebrew

package main

import (
	"embed"
	"fmt"
	"os"
	"path/filepath"
)

//go:embed dist/cliairplay dist/lib/ld-linux-aarch64.so.1 dist/lib/libc.so.6 dist/lib/libm.so.6 dist/lib/libgcc_s.so.1 dist/lib/libstdc++.so.6
var bundle embed.FS

func unpack() (string, func(), error) {
	root, err := os.MkdirTemp("/tmp", "mini-out-")
	if err != nil {
		return "", nil, err
	}
	cleanup := func() {
		if err := os.RemoveAll(root); err != nil {
			fmt.Fprintln(os.Stderr, err)
		}
	}
	if err = os.Mkdir(filepath.Join(root, "lib"), 0700); err != nil {
		cleanup()
		return "", nil, err
	}
	for _, name := range []string{"cliairplay", "lib/ld-linux-aarch64.so.1", "lib/libc.so.6", "lib/libm.so.6", "lib/libgcc_s.so.1", "lib/libstdc++.so.6"} {
		data, err := bundle.ReadFile("dist/" + name)
		if err != nil {
			cleanup()
			return "", nil, err
		}
		if err = os.WriteFile(filepath.Join(root, name), data, 0700); err != nil {
			cleanup()
			return "", nil, err
		}
	}
	return root, cleanup, nil
}
