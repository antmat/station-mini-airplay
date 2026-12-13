package main

import (
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

const dacpID = "4D494E49C42A51F6"

func pairing(raw []byte) (string, error) {
	value, ok := strings.CutPrefix(strings.TrimSpace(string(raw)), "CREDENTIALS: ")
	if !ok || len(value) != 192 {
		return "", fmt.Errorf("invalid pairing record")
	}
	if _, err := hex.DecodeString(value); err != nil {
		return "", fmt.Errorf("invalid pairing encoding")
	}
	return value, nil
}

func pair(path, host, port, target string) error {
	cmd, err := sender(path, "--pair-setup", "--port", port, "--dacp", dacpID, "--client-name", "Station Mini", host)
	if err != nil {
		return err
	}
	cmd.Stdin, cmd.Stderr = os.Stdin, os.Stderr
	raw, err := cmd.Output()
	if err != nil {
		return err
	}
	if _, err := pairing(raw); err != nil {
		return err
	}
	f, err := os.CreateTemp(filepath.Dir(target), ".pair-")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	_, err = f.Write(raw)
	closed := f.Close()
	if err != nil {
		return err
	}
	if closed != nil {
		return closed
	}
	return os.Rename(f.Name(), target)
}
