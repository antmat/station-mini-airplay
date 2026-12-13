package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/netip"
	"os"
	"path/filepath"
	"strconv"
)

type settings struct {
	Receiver string
	Protocol string
	Volume   int
	Gain     int
	Port     int
	Device   string
	Mute     bool
	Voice    bool
}

func pluginArgs(config, data string) ([]string, error) {
	raw, err := os.ReadFile(config)
	if err != nil {
		return nil, err
	}
	var cfg settings
	if err = json.Unmarshal(raw, &cfg); err != nil {
		return nil, err
	}
	ip, err := netip.ParseAddr(cfg.Receiver)
	if err != nil || !ip.IsPrivate() || !ip.Is4() {
		return nil, fmt.Errorf("укажи локальный IPv4-адрес приёмника в настройках")
	}
	if cfg.Device != "0,0" && cfg.Device != "0,1" {
		return nil, fmt.Errorf("invalid Mini output")
	}
	args := []string{"send", "--device", cfg.Device, "--port", strconv.Itoa(cfg.Port), "--volume", strconv.Itoa(cfg.Volume), "--gain", strconv.Itoa(cfg.Gain)}
	switch cfg.Protocol {
	case "apple", "apple-ptp":
		if !filepath.IsAbs(data) {
			return nil, fmt.Errorf("invalid plugin data directory")
		}
		target := filepath.Join(data, "pair-"+ip.String())
		if _, err := os.Stat(target); err != nil {
			return nil, fmt.Errorf("нужно сопряжение с Apple TV %s, см. README: %w", ip, err)
		}
		args = append(args, "--protocol", "airplay2", "--pair-file", target)
		if cfg.Protocol == "apple-ptp" {
			args = append(args, "--ptp")
		}
	case "airplay2", "raop":
		args = append(args, "--protocol", cfg.Protocol)
	default:
		return nil, fmt.Errorf("unknown receiver protocol")
	}
	if cfg.Voice {
		args[0] = "voice"
	}
	if cfg.Mute {
		args = append(args, "--mute")
	}
	return append(args, ip.String()), nil
}

func launch(ctx context.Context, args []string) error {
	if len(args) == 0 && os.Getenv("ALICE_PLUGIN_ID") == "mini-airplay-out" {
		var err error
		args, err = pluginArgs(os.Getenv("ALICE_CONFIG_PATH"), os.Getenv("ALICE_PLUGIN_DATA"))
		if err != nil {
			return err
		}
	}
	root, cleanup, err := unpack()
	if err != nil {
		return err
	}
	defer cleanup()
	runtimeDir = root
	if len(args) > 0 && args[0] == "voice" {
		args[0] = "send"
		events := make(chan route, 2)
		go watch(ctx, events)
		return voiceMode(ctx, events, func(session context.Context) error { return run(session, args) })
	}
	return run(ctx, args)
}
