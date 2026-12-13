package main

import (
	"bufio"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/netip"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"
)

var runtimeDir string

func sender(path string, args ...string) (*exec.Cmd, error) {
	if path != "" {
		return exec.Command(path, args...), nil
	}
	dir := runtimeDir
	lib := filepath.Join(dir, "lib")
	return exec.Command(filepath.Join(lib, "ld-linux-aarch64.so.1"), append([]string{"--library-path", lib, filepath.Join(dir, "cliairplay")}, args...)...), nil
}

func transmit(ctx context.Context, path string, args []string, mute bool, produce func(context.Context, io.Writer) error) (result error) {
	dir, err := os.MkdirTemp("/tmp", "airplay-")
	if err != nil {
		return err
	}
	defer os.Remove(dir)
	fifo := filepath.Join(dir, "control")
	if err := syscall.Mkfifo(fifo, 0600); err != nil {
		return err
	}
	defer os.Remove(fifo)
	ctrl, err := os.OpenFile(fifo, os.O_RDWR|syscall.O_NONBLOCK, 0)
	if err != nil {
		return err
	}
	defer ctrl.Close()
	cmd, err := sender(path, append([]string{"--cmdpipe", fifo}, args...)...)
	if err != nil {
		return err
	}
	in, err := cmd.StdinPipe()
	if err != nil {
		return err
	}
	defer in.Close()
	logs, writer, err := os.Pipe()
	if err != nil {
		return err
	}
	defer logs.Close()
	cmd.Stderr, cmd.Stdout = writer, writer
	if err := cmd.Start(); err != nil {
		writer.Close()
		return err
	}
	writer.Close()
	done := make(chan struct{})
	go func() { cmd.Wait(); close(done) }()
	defer func() {
		select {
		case <-done:
			return
		default:
		}
		fmt.Fprint(ctrl, "ACTION=STOP\n")
		in.Close()
		select {
		case <-done:
		case <-time.After(600 * time.Millisecond):
			cmd.Process.Kill()
			<-done
		}
	}()
	connected := make(chan struct{}, 1)
	started := make(chan struct{}, 1)
	drained := make(chan struct{}, 1)
	ready := make(chan struct{}, 1)
	go func() {
		scan := bufio.NewScanner(logs)
		for scan.Scan() {
			line := scan.Text()
			if strings.Contains(line, "[STATUS] playing elapsed_ms=") {
				continue
			}
			if strings.Contains(line, "[STATUS]") || strings.Contains(line, "[ERROR]") || strings.Contains(line, "[WARN]") {
				fmt.Fprintln(os.Stderr, line)
			}
			if strings.Contains(line, "[STATUS] clock_ready") && (strings.Contains(line, "state=ready") || strings.Contains(line, "mode=ntp")) {
				select {
				case ready <- struct{}{}:
				default:
				}
			}
			if strings.Contains(line, "[STATUS] eof") {
				select {
				case drained <- struct{}{}:
				default:
				}
			}
			if strings.Contains(line, "[STATUS] connected") {
				select {
				case connected <- struct{}{}:
				default:
				}
			}
			if strings.Contains(line, "[STATUS] started ") {
				select {
				case started <- struct{}{}:
				default:
				}
			}
		}
	}()
	wait := func(ch <-chan struct{}, stage string) error {
		select {
		case <-ch:
			return nil
		case <-done:
			return fmt.Errorf("sender exited during %s (%s)", stage, cmd.ProcessState)
		case <-time.After(25 * time.Second):
			return fmt.Errorf("timeout during %s", stage)
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	if err := wait(connected, "connect"); err != nil {
		return err
	}
	if err := wait(ready, "clock sync"); err != nil {
		return err
	}
	if _, err := in.Write(make([]byte, 441*4)); err != nil {
		return err
	}
	if _, err := fmt.Fprintf(ctrl, "TITLE=Station Mini\nARTIST=Alice\nDURATION=0\nACTION=SENDMETA\nSTART_UNIX_MS=%d\nACTION=START\n", time.Now().UnixMilli()+1800); err != nil {
		return err
	}
	if err := wait(started, "start"); err != nil {
		return err
	}
	if mute {
		enabled, err := speakerEnabled()
		if err != nil {
			return err
		}
		if enabled {
			defer func() {
				if err := setSpeaker(true); err != nil {
					result = fmt.Errorf("restore speaker: %w", err)
				}
			}()
			if err := setSpeaker(false); err != nil {
				return err
			}
		}
	}
	child, cancel := context.WithCancel(ctx)
	defer cancel()
	output := make(chan error, 1)
	go func() { output <- produce(child, in) }()
	select {
	case <-done:
		return fmt.Errorf("sender disconnected (%s)", cmd.ProcessState)
	case <-ctx.Done():
		return ctx.Err()
	case err := <-output:
		if err != nil {
			return err
		}
	}
	in.Close()
	if err := wait(drained, "drain"); err != nil {
		return err
	}
	if _, err := fmt.Fprint(ctrl, "ACTION=STOP\n"); err != nil {
		return err
	}
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-done:
		if !cmd.ProcessState.Success() {
			return fmt.Errorf("sender failed: %s", cmd.ProcessState)
		}
		return nil
	case <-time.After(12 * time.Second):
		return errors.New("sender failed to drain")
	}
}

func run(ctx context.Context, argv []string) error {
	if len(argv) == 0 {
		return errors.New("usage: station-airplay check | probe [--device 0,0] | tone|send [options] RECEIVER_IP")
	}
	flags := flag.NewFlagSet(argv[0], flag.ContinueOnError)
	hw := flags.String("device", "0,0", "ALSA playback card,device")
	path := flags.String("sender", "", "use a native cliairplay executable")
	protocol := flags.String("protocol", "raop", "raop, airplay2, airplay2-compat")
	port := flags.Int("port", 0, "receiver port (default 5000 or 7000)")
	volume := flags.Int("volume", 25, "initial receiver volume, 0-100")
	pairFile := flags.String("pair-file", "", "private pairing file on the station")
	duration := flags.Duration("duration", 0, "end the test stream after the specified duration")
	gain := flags.Int("gain", 0, "software gain, 0 to 18 dB")
	mute := flags.Bool("mute", false, "mute local Mini speaker only during transmission")
	ptp := flags.Bool("ptp", false, "use PTP for native AirPlay 2")
	encrypt := flags.Bool("encrypt", false, "enable RAOP encryption")
	if err := flags.Parse(argv[1:]); err != nil {
		return err
	}
	device, err := playback(*hw)
	if err != nil {
		return err
	}
	switch argv[0] {
	case "check":
		cmd, err := sender(*path, "--check")
		if err != nil {
			return err
		}
		cmd.Stdout = os.Stdout
		cmd.Stderr = os.Stderr
		return cmd.Run()
	case "probe":
		return device.probe(ctx)
	case "tone", "send", "pair":
	default:
		return fmt.Errorf("unknown command %q", argv[0])
	}
	addr, err := netip.ParseAddr(flags.Arg(0))
	if flags.NArg() != 1 || err != nil || !addr.Is4() || (!addr.IsPrivate() && !addr.IsLoopback() && !addr.IsLinkLocalUnicast()) {
		return errors.New("expected one local IPv4 receiver address after options")
	}
	if *protocol != "raop" && *protocol != "airplay2" && *protocol != "airplay2-compat" {
		return errors.New("unsupported protocol")
	}
	if *gain < 0 || *gain > 18 {
		return errors.New("invalid gain")
	}
	if *volume < 0 || *volume > 100 || *port < 0 || *port > 65535 {
		return errors.New("invalid volume or port")
	}
	if *port == 0 {
		*port = 5000
		if *protocol != "raop" {
			*port = 7000
		}
	}
	args := []string{"--protocol", *protocol, "--port", strconv.Itoa(*port), "--volume", strconv.Itoa(*volume), "--client-name", "Station Mini"}
	if argv[0] == "pair" {
		if *pairFile == "" || *protocol != "airplay2" {
			return errors.New("pair requires --protocol airplay2 and --pair-file")
		}
		return pair(*path, addr.String(), strconv.Itoa(*port), *pairFile)
	}
	if *pairFile != "" {
		if *protocol != "airplay2" {
			return errors.New("pairing requires AirPlay 2")
		}
		raw, err := os.ReadFile(*pairFile)
		if err != nil {
			return err
		}
		auth, err := pairing(raw)
		if err != nil {
			return err
		}
		args = append(args, "--dacp", dacpID, "--auth", auth)
	}
	if addr.IsLoopback() {
		args = append(args, "--if", "127.0.0.1")
	}
	if *ptp {
		args = append(args, "--ptp", "--latency", "1500")
	} else if *protocol == "airplay2" {
		args = append(args, "--timing", "ntp", "--latency", "1500")
	}
	if *encrypt {
		args = append(args, "--encrypt")
	}
	source := device.stream
	if *duration > 0 {
		source = func(ctx context.Context, w io.Writer) error {
			bounded, cancel := context.WithTimeout(ctx, *duration)
			defer cancel()
			err := device.stream(bounded, w)
			if err == context.DeadlineExceeded {
				return nil
			}
			return err
		}
	}
	if argv[0] == "tone" {
		source = tone
	} else {
		var test snapshot
		if err := device.read(&test); err != nil {
			return err
		}
	}
	if *gain != 0 {
		rawSource := source
		source = func(ctx context.Context, w io.Writer) error { return rawSource(ctx, amplifier{w, scale(*gain)}) }
	}
	return transmit(ctx, *path, append(args, addr.String()), *mute, source)
}

func main() {
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()
	if err := launch(ctx, os.Args[1:]); err != nil && !errors.Is(err, context.Canceled) && !errors.Is(err, flag.ErrHelp) {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
