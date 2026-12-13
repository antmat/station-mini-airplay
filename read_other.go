//go:build !linux

package main

import "errors"

func (d device) read(s *snapshot) error {
	return errors.New("ALSA playback is available on Linux only")
}
