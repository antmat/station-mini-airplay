package main

import (
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"
	"syscall"
	"time"
)

func (d device) read(s *snapshot) error {
	s.format = format{}
	// ALSA O_APPEND only joins a busy substream. Drop this reference on
	// every poll so the last real player can close and reopen the device.
	fd, err := syscall.Open(d.node, syscall.O_RDONLY|syscall.O_APPEND|syscall.O_NONBLOCK|syscall.O_CLOEXEC, 0)
	if errors.Is(err, syscall.EBADFD) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("attach to %s: %w", d.node, err)
	}
	defer syscall.Close(fd)
	params, err := os.ReadFile(d.dir + "/hw_params")
	if err != nil {
		return err
	}
	if strings.TrimSpace(string(params)) == "no setup" || strings.TrimSpace(string(params)) == "closed" {
		return nil
	}
	f, err := parseFormat(string(params))
	if err != nil {
		return err
	}
	raw, err := os.ReadFile(d.dir + "/status")
	if err != nil {
		return err
	}
	status := string(raw)
	if prop(status, "state") != "RUNNING" {
		if prop(status, "state") == "" {
			return fmt.Errorf("ALSA status unavailable: %s", status)
		}
		return nil
	}
	s.at = time.Now()
	s.ptr, err = strconv.ParseUint(prop(status, "hw_ptr"), 10, 64)
	if err != nil {
		return fmt.Errorf("missing ALSA hw_ptr: %w", err)
	}
	s.start = prop(status, "trigger_time")
	s.owner = prop(status, "owner_pid")
	if s.start == "" || s.owner == "" {
		return errors.New("missing ALSA stream identity")
	}
	region, err := syscall.Mmap(fd, 0, f.frames*f.channels*f.width, syscall.PROT_READ, syscall.MAP_SHARED)
	if err != nil {
		return fmt.Errorf("read-only mmap %s: %w", d.node, err)
	}
	s.format = f
	s.copyAhead(region)
	return syscall.Munmap(region)
}
