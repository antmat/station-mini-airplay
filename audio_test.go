package main

import (
	"bytes"
	"encoding/binary"
	"io"
	"math"
	"testing"
	"time"
)

func TestIdleClock(t *testing.T) {
	out := pcmOutput{dst: io.Discard}
	const duration = 6 * time.Hour
	for at := time.Duration(0); at < duration; at += 41477 * time.Microsecond {
		if err := out.pad(at, false); err != nil {
			t.Fatal(err)
		}
		want := int64(at) * 44100 / int64(time.Second)
		if out.frames > want || want-out.frames >= 1764 {
			t.Fatalf("at %v sent %d frames, expected %d with <40ms pending", at, out.frames, want)
		}
	}
	if err := out.pad(duration, true); err != nil || out.frames != 6*3600*44100 {
		t.Fatal(err, out.frames)
	}
}

func TestPlaybackAndIdleTransitions(t *testing.T) {
	var dst bytes.Buffer
	out := pcmOutput{dst: &dst}
	music := bytes.Repeat([]byte{1, 2, 3, 4}, 441)
	if err := out.write(music); err != nil {
		t.Fatal(err)
	}
	if err := out.pad(30*time.Millisecond, false); err != nil || !bytes.Equal(dst.Bytes(), music) {
		t.Fatal("short pause was not batched", err)
	}
	if err := out.pad(30*time.Millisecond, true); err != nil || dst.Len() != 1323*4 {
		t.Fatal("resume lost the tail of a pause", err, dst.Len())
	}
	if err := out.pad(330*time.Millisecond, false); err != nil {
		t.Fatal(err)
	}
	if err := out.write(music); err != nil {
		t.Fatal(err)
	}
	want := append(bytes.Clone(music), make([]byte, 320*44100/1000*4)...)
	want = append(want, music...)
	if !bytes.Equal(dst.Bytes(), want) {
		t.Fatalf("gap spanning multiple writes: got %d bytes, want %d", dst.Len(), len(want))
	}
}

func TestIdleClockAfterSeveralDays(t *testing.T) {
	const days = 7
	out := pcmOutput{dst: io.Discard, frames: days*86400*44100 - 1}
	if err := out.pad(days*24*time.Hour, true); err != nil || out.frames != days*86400*44100 {
		t.Fatal(err, out.frames)
	}
}

func TestPlaybackRing(t *testing.T) {
	f, err := parseFormat("access: MMAP_INTERLEAVED\nchannels: 2\nformat: S16_LE\nrate: 48000 (48000/1)\nbuffer_size: 8192\n")
	if err != nil {
		t.Fatal(err)
	}
	s := snapshot{format: f, ptr: 8190, owner: "42", start: "1.2", at: time.Now()}
	ring := make([]byte, f.frames*4)
	for i := range f.frames {
		binary.LittleEndian.PutUint32(ring[i*4:], uint32(i))
	}
	s.copyAhead(ring)
	clear(ring)
	other := s
	other.ptr += 4
	got, ok := s.played(&other)
	if !ok || len(got) != 16 {
		t.Fatal(ok, len(got))
	}
	for i, want := range []uint32{8190, 8191, 0, 1} {
		if binary.LittleEndian.Uint32(got[i*4:]) != want {
			t.Fatal(i)
		}
	}
	if buf, ok := s.played(&s); !ok || len(buf) != 0 {
		t.Fatal("stationary pointer replayed old data")
	}
	for _, change := range []func(*snapshot){
		func(q *snapshot) { q.owner = "43" }, func(q *snapshot) { q.start = "3.0" }, func(q *snapshot) { q.ptr = 1 },
		func(q *snapshot) { q.rate = 0 }, func(q *snapshot) { q.ptr += 8192 }, func(q *snapshot) { q.at = q.at.Add(time.Second) },
	} {
		q := other
		change(&q)
		if data, ok := s.played(&q); ok || len(data) > 0 {
			t.Fatal("stale playback")
		}
	}
}
func TestPlaybackOnly(t *testing.T) {
	for _, s := range []string{"0,2c", "../0,0", "0,0/../1c", "0,-1", "0", "0,0000c"} {
		if _, err := playback(s); err == nil {
			t.Fatal(s)
		}
	}
	d, err := playback("0,0")
	if err != nil || d.node != "/dev/snd/pcmC0D0p" {
		t.Fatal(d, err)
	}
	for _, s := range []string{"closed", "access: RW_INTERLEAVED\nformat: S16_LE\nchannels: 2\nrate: 44100\nbuffer_size: 1024", "access: MMAP_INTERLEAVED\nformat: S32_LE\nchannels: 8\nrate: 48000\nbuffer_size: 1024"} {
		if _, err := parseFormat(s); err == nil {
			t.Fatal("accepted invalid format")
		}
	}
}
func TestResample(t *testing.T) {
	samples := make([]byte, 48000*4)
	for i := range 48000 {
		binary.LittleEndian.PutUint16(samples[4*i:], uint16(int16(5000*math.Sin(float64(i)*2*math.Pi*1000/48000))))
	}
	want := newResampler().convert(samples, nil)
	var got []byte
	r := newResampler()
	for len(samples) > 0 {
		n := min(len(samples), 4*193)
		got = r.convert(samples[:n], got)
		samples = samples[n:]
	}
	if len(got) != 44100*4 || !bytes.Equal(got, want) {
		t.Fatal("chunk boundaries affect audio")
	}
	last, count := 0, 0
	for i := 0; i < len(got); i += 4 {
		if binary.LittleEndian.Uint16(got[i+2:]) != 0 {
			t.Fatal("stereo crosstalk")
		}
		value := int(int16(binary.LittleEndian.Uint16(got[i:])))
		if i > 128 && last <= 0 && value > 0 {
			count++
		}
		last = value
	}
	if count < 997 || count > 1001 {
		t.Fatal(count)
	}
}
func TestGain(t *testing.T) {
	var b bytes.Buffer
	src := []byte{0xff, 0x7f, 0, 0x80, 0, 0, 1, 0}
	if _, err := (amplifier{&b, 2}).Write(src); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(b.Bytes(), []byte{0xff, 0x7f, 0, 0x80, 0, 0, 2, 0}) || src[6] != 1 {
		t.Fatal(b.Bytes())
	}
}
