package main

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"strings"
	"time"

	"google.golang.org/protobuf/encoding/protowire"
)

const aliceEndpoint = "127.0.0.1:9875"

func field(msg []byte, id protowire.Number, wire protowire.Type) []byte {
	for len(msg) > 0 {
		number, t, n := protowire.ConsumeTag(msg)
		if n < 0 {
			return nil
		}
		msg = msg[n:]
		size := protowire.ConsumeFieldValue(number, t, msg)
		if size < 0 {
			return nil
		}
		if number == id && t == wire {
			return msg[:size]
		}
		msg = msg[size:]
	}
	return nil
}

func blob(msg []byte, id protowire.Number) []byte {
	b, _ := protowire.ConsumeBytes(field(msg, id, protowire.BytesType))
	return b
}
func number(msg []byte, id protowire.Number) uint64 {
	v, _ := protowire.ConsumeVarint(field(msg, id, protowire.VarintType))
	return v
}

type route uint8

const (
	ignore route = iota
	remote
	local
)

func command(msg []byte) (route, string) {
	if number(msg, 253) != 3 {
		return ignore, ""
	}
	state := blob(msg, 252)
	if mode := number(state, 1); mode != 1 && mode != 3 {
		return ignore, ""
	}
	result := blob(state, 15)
	// Quasar reports partial speech too. Both final flags must be set
	// and the recognized phrase must belong to this request.
	if number(result, 2) != 1 || number(result, 4) != 1 {
		return ignore, ""
	}
	text, id := blob(result, 1), blob(state, 7)
	if len(id) != 36 || len(text) == 0 || len(text) > 512 || !bytes.Equal(text, blob(state, 2)) {
		return ignore, ""
	}
	phrase := strings.ToLower(strings.Trim(string(text), " \t\r\n.,!?"))
	phrase = strings.TrimPrefix(phrase, "алиса, ")
	phrase = strings.TrimPrefix(phrase, "алиса ")
	switch strings.Join(strings.Fields(phrase), " ") {
	case "звук на телевизор":
		return remote, string(id)
	case "звук на колонку":
		return local, string(id)
	}
	return ignore, ""
}

func bytesField(dst []byte, id protowire.Number, b []byte) []byte {
	return protowire.AppendBytes(protowire.AppendTag(dst, id, protowire.BytesType), b)
}

func framed(b []byte) []byte {
	return append(binary.LittleEndian.AppendUint32(nil, uint32(len(b))), b...)
}

// Quasar can only cancel the current conversation. Issue this once,
// immediately on an exact final match, never on a timer or on reconnect.
func finishCommand(conn net.Conn) error {
	rpc := bytesField(nil, 7, []byte("AliceCapability"))
	rpc = bytesField(rpc, 8, []byte{8, 3})
	msg := protowire.AppendVarint(protowire.AppendTag(bytesField(nil, 252, rpc), 253, protowire.VarintType), 210)
	if err := conn.SetWriteDeadline(time.Now().Add(150 * time.Millisecond)); err != nil {
		return err
	}
	_, err := conn.Write(framed(msg))
	return err
}

func readCommands(ctx context.Context, conn net.Conn, out chan<- route, recent *[32]string) error {
	var size [4]byte
	var buf []byte
	for {
		if _, err := io.ReadFull(conn, size[:]); err != nil {
			return err
		}
		n := binary.LittleEndian.Uint32(size[:])
		if n == 0 || n > 512*1024 {
			return errors.New("invalid Quasar frame length")
		}
		if uint32(cap(buf)) < n {
			buf = make([]byte, n)
		}
		buf = buf[:n]
		if _, err := io.ReadFull(conn, buf); err != nil {
			return err
		}
		target, id := command(buf)
		clear(buf)
		if target == ignore {
			continue
		}
		duplicate := false
		for _, prev := range recent {
			if prev == id {
				duplicate = true
				break
			}
		}
		if duplicate {
			continue
		}
		copy(recent[1:], recent[:len(recent)-1])
		recent[0] = id
		if err := finishCommand(conn); err != nil {
			fmt.Fprintln(os.Stderr, "Quasar command acknowledgement:", err)
		}
		select {
		case out <- target:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
}

func watch(ctx context.Context, out chan<- route) {
	var recent [32]string
	dialer := net.Dialer{Timeout: 2 * time.Second}
	for ctx.Err() == nil {
		conn, err := dialer.DialContext(ctx, "tcp4", aliceEndpoint)
		if err == nil {
			fmt.Println("Голосовое управление готово")
			stop := context.AfterFunc(ctx, func() { conn.Close() })
			err = readCommands(ctx, conn, out, &recent)
			stop()
			conn.Close()
			if ctx.Err() != nil {
				return
			}
			select {
			case out <- local:
			case <-ctx.Done():
				return
			}
		}
		fmt.Fprintln(os.Stderr, "Quasar IPC:", err)
		select {
		case <-time.After(2 * time.Second):
		case <-ctx.Done():
			return
		}
	}
}

func voiceMode(ctx context.Context, commands <-chan route, stream func(context.Context) error) error {
	var cancel context.CancelFunc
	var finished chan error
	stop := func() {
		if finished != nil {
			cancel()
			err := <-finished
			if err != nil && !errors.Is(err, context.Canceled) {
				fmt.Fprintln(os.Stderr, err)
			}
			finished = nil
		}
	}
	defer stop()
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case err := <-finished:
			cancel()
			finished = nil
			fmt.Fprintln(os.Stderr, "Сеанс AirPlay завершён:", err)
		case target := <-commands:
			switch target {
			case local:
				stop()
				fmt.Println("Выход звука — Мини")
			case remote:
				if finished != nil {
					continue
				}
				fmt.Println("Подключаю AirPlay")
				session, endSession := context.WithCancel(ctx)
				cancel = endSession
				finished = make(chan error, 1)
				go func(ch chan error) { defer endSession(); ch <- stream(session) }(finished)
			}
		}
	}
}
