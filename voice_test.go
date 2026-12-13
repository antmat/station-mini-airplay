package main

import (
	"context"
	"encoding/binary"
	"io"
	"net"
	"strings"
	"testing"
	"time"

	"google.golang.org/protobuf/encoding/protowire"
)

func asr(text string, final, mode byte, id string) []byte {
	recognition := bytesField(nil, 1, []byte(text))
	recognition = append(recognition, 16, final, 32, 1)
	state := bytesField([]byte{8, mode}, 2, []byte(text))
	state = bytesField(state, 7, []byte(id))
	state = bytesField(state, 15, recognition)
	return protowire.AppendVarint(protowire.AppendTag(bytesField(nil, 252, state), 253, protowire.VarintType), 3)
}
func TestVoicePhrases(t *testing.T) {
	id := strings.Repeat("x", 36)
	for _, tc := range []struct {
		text        string
		final, mode byte
		want        route
	}{
		{"Алиса, звук на телевизор!", 1, 1, remote}, {"звук на колонку", 1, 3, local},
		{"звук на телевизор", 0, 3, ignore}, {"звук на колонку", 1, 2, ignore},
		{"не переключай звук на телевизор", 1, 3, ignore}, {"звук на телевизор погромче", 1, 3, ignore},
		{"пауза", 1, 3, ignore}, {"громче", 1, 3, ignore},
	} {
		raw := asr(tc.text, tc.final, tc.mode, id)
		if got, _ := command(raw); got != tc.want {
			t.Fatal(tc.text, got)
		}
		for i := range raw {
			if got, _ := command(raw[:i]); got != ignore {
				t.Fatal("truncated", i, got)
			}
		}
	}
}
func TestDedup(t *testing.T) {
	a, b := net.Pipe()
	defer a.Close()
	defer b.Close()
	b.SetDeadline(time.Now().Add(2 * time.Second))
	events := make(chan route, 3)
	done := make(chan error, 1)
	go func() { done <- readCommands(context.Background(), a, events, new([32]string)) }()
	send := func(s string, id string) {
		t.Helper()
		if _, err := b.Write(framed(asr(s, 1, 3, strings.Repeat(id, 36)))); err != nil {
			t.Fatal(err)
		}
	}
	check := func() {
		t.Helper()
		var n uint32
		if err := binary.Read(b, binary.LittleEndian, &n); err != nil {
			t.Fatal(err)
		}
		ack := make([]byte, n)
		if _, err := io.ReadFull(b, ack); err != nil {
			t.Fatal(err)
		}
		rpc := blob(ack, 252)
		if number(ack, 253) != 210 || string(blob(rpc, 7)) != "AliceCapability" || number(blob(rpc, 8), 1) != 3 {
			t.Fatal("invalid acknowledgement")
		}
	}
	send("дальше", "a")
	send("звук на телевизор", "b")
	check()
	send("звук на телевизор", "b")
	send("звук на колонку", "c")
	check()
	b.Close()
	if err := <-done; err != io.EOF {
		t.Fatal(err)
	}
	if len(events) != 2 || <-events != remote || <-events != local {
		t.Fatal("wrong events")
	}
}
func TestVoiceRouting(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	events := make(chan route, 5)
	running := make(chan bool, 5)
	done := make(chan error, 1)
	go func() {
		done <- voiceMode(ctx, events, func(call context.Context) error { running <- true; <-call.Done(); running <- false; return call.Err() })
	}()
	for _, r := range []route{local, remote, remote, local, remote} {
		events <- r
	}
	for _, expected := range []bool{true, false, true} {
		select {
		case state := <-running:
			if state != expected {
				t.Fatal("overlapping streams")
			}
		case <-ctx.Done():
			t.Fatal("stalled")
		}
	}
	cancel()
	if err := <-done; err != context.Canceled {
		t.Fatal(err)
	}
	if len(running) != 1 || <-running {
		t.Fatal("stream not stopped on exit")
	}
}
