package main

import (
	"encoding/binary"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"
)

type device struct{ dir, node string }

func playback(s string) (device, error) {
	c, d, ok := strings.Cut(s, ",")
	card, e1 := strconv.ParseUint(c, 10, 8)
	dev, e2 := strconv.ParseUint(d, 10, 8)
	if !ok || e1 != nil || e2 != nil {
		return device{}, errors.New("expected playback card,device (for example 0,2)")
	}
	return device{fmt.Sprintf("/proc/asound/card%d/pcm%dp/sub0", card, dev), fmt.Sprintf("/dev/snd/pcmC%dD%dp", card, dev)}, nil
}

type format struct{ rate, channels, width, frames int }

func prop(b string, field string) string {
	for len(b) > 0 {
		var line string
		line, b, _ = strings.Cut(b, "\n")
		k, v, ok := strings.Cut(line, ":")
		if ok && strings.TrimSpace(k) == field {
			val, _, _ := strings.Cut(strings.TrimSpace(v), " ")
			return val
		}
	}
	return ""
}

func parseFormat(b string) (format, error) {
	var f format
	f.rate, _ = strconv.Atoi(prop(b, "rate"))
	f.channels, _ = strconv.Atoi(prop(b, "channels"))
	f.frames, _ = strconv.Atoi(prop(b, "buffer_size"))
	switch prop(b, "format") {
	case "S16_LE":
		f.width = 2
	case "S32_LE":
		f.width = 4
	}
	if prop(b, "access") != "MMAP_INTERLEAVED" || f.width == 0 || (f.channels != 1 && f.channels != 2) || (f.rate != 44100 && f.rate != 48000) || f.frames < 256 || f.frames > 131072 {
		return format{}, fmt.Errorf("unsupported ALSA playback parameters\n%s", b)
	}
	return f, nil
}

type snapshot struct {
	format
	ptr          uint64
	start, owner string
	at           time.Time
	samples      []byte
}

func (s *snapshot) copyAhead(ring []byte) {
	// dmix may clear frames immediately after playback. Save the upcoming
	// audio now and only emit the part the next hardware position confirms.
	stride := s.width * s.channels
	size := min(s.frames, s.rate/16) * stride
	if cap(s.samples) < size {
		s.samples = make([]byte, size)
	}
	s.samples = s.samples[:size]
	offset := int(s.ptr%uint64(s.frames)) * stride
	n := copy(s.samples, ring[offset:])
	copy(s.samples[n:], ring[:size-n])
}

func (s *snapshot) played(next *snapshot) ([]byte, bool) {
	if s.rate == 0 || s.format != next.format || s.start != next.start || s.owner != next.owner || next.ptr < s.ptr {
		return nil, false
	}
	frames := next.ptr - s.ptr
	stride := s.width * s.channels
	if frames > uint64(len(s.samples)/stride) || next.at.Sub(s.at) > time.Second/15 {
		return nil, false
	}
	return s.samples[:int(frames)*stride], true
}

func (f format) stereo(in []byte, out []byte) []byte {
	for len(in) > 0 {
		l := binary.LittleEndian.Uint16(in[f.width-2:])
		r := binary.LittleEndian.Uint16(in[f.channels*f.width-2:])
		out = binary.LittleEndian.AppendUint16(out, l)
		out = binary.LittleEndian.AppendUint16(out, r)
		in = in[f.channels*f.width:]
	}
	return out
}
