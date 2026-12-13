//go:build !linux || !arm64

package main

import "errors"

func speakerControl(bool, int64) (int64, error) {
	return 0, errors.New("SPK mute requires Station Mini Linux arm64")
}
