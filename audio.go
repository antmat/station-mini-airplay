package main

import (
	"context"
	"encoding/binary"
	"fmt"
	"io"
	"math"
	"time"
)

// 48000 / 44100 = 160 / 147. Retain the filter history and fractional
// position across polling boundaries, including nonintegral packet lengths.
type resampler struct {
	taps       [147][32]float64
	buf        [32][2]float64
	pos, phase int
}

func newResampler() *resampler {
	r := new(resampler)
	for p := range r.taps {
		sum := 0.
		for i := range r.taps[p] {
			x := float64(i) - 15.5 + float64(p)/147
			v := math.Sin(0.87*math.Pi*x) / (math.Pi * x) * (0.5 + 0.5*math.Cos(math.Pi*x/16))
			r.taps[p][i] = v
			sum += v
		}
		for i := range r.taps[p] {
			r.taps[p][i] /= sum
		}
	}
	return r
}

func (r *resampler) convert(in, out []byte) []byte {
	for len(in) > 0 {
		r.buf[r.pos] = [2]float64{float64(int16(binary.LittleEndian.Uint16(in))), float64(int16(binary.LittleEndian.Uint16(in[2:])))}
		in = in[4:]
		r.pos = (r.pos + 1) % 32
		if r.phase < 147 {
			var l, h float64
			for j, w := range r.taps[r.phase] {
				s := r.buf[(r.pos+31-j)&31]
				l += w * s[0]
				h += w * s[1]
			}
			for _, v := range [2]float64{l, h} {
				out = binary.LittleEndian.AppendUint16(out, uint16(int16(math.Round(min(32767, max(-32768, v))))))
			}
			r.phase += 160
		}
		r.phase -= 147
	}
	return out
}

func tone(ctx context.Context, w io.Writer) error {
	block := make([]byte, 4410*4)
	for i := 0; i < 4410; i++ {
		v := uint16(int16(1600 * math.Sin(2*math.Pi*float64(i)*44/4410)))
		binary.LittleEndian.PutUint16(block[4*i:], v)
		binary.LittleEndian.PutUint16(block[4*i+2:], v)
	}
	ticker := time.NewTicker(100 * time.Millisecond)
	defer ticker.Stop()
	for i := 0; i < 40; i++ {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-ticker.C:
		}
		if _, err := w.Write(block); err != nil {
			return err
		}
	}
	return nil
}

func (d device) stream(ctx context.Context, w io.Writer) error {
	var prev, now snapshot
	var pcm, converted []byte
	r := newResampler()
	poll := time.NewTicker(4 * time.Millisecond)
	defer poll.Stop()
	last := time.Now()
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-poll.C:
		}
		if err := d.read(&now); err != nil {
			return err
		}
		segment, ok := prev.played(&now)
		if !ok {
			if now.rate != 0 {
				fmt.Printf("%s: %d Hz, %d channels, %d bits, %d frames\n", d.node, now.rate, now.channels, 8*now.width, now.frames)
			} else if prev.rate != 0 {
				fmt.Println("playback idle")
			}
			r.phase = 0
			clear(r.buf[:])
		}
		if len(segment) > 0 {
			pcm = prev.stereo(segment, pcm[:0])
			data := pcm
			if prev.rate == 48000 {
				converted = r.convert(pcm, converted[:0])
				data = converted
			}
			if _, err := w.Write(data); err != nil {
				return err
			}
			last = time.Now()
		} else if time.Since(last) > 40*time.Millisecond && (now.rate == 0 || time.Since(last) > 100*time.Millisecond) {
			frames := min(4410, int(time.Since(last)*44100/time.Second))
			if _, err := w.Write(make([]byte, frames*4)); err != nil {
				return err
			}
			last = time.Now()
		}
		prev, now = now, prev
	}
}

type meter struct {
	peak, frames int
	power        float64
}

func (m *meter) Write(p []byte) (int, error) {
	for i := 0; i < len(p); i += 2 {
		a := int(int16(binary.LittleEndian.Uint16(p[i:])))
		m.peak = max(m.peak, a, -a)
		m.power += float64(a * a)
	}
	m.frames += len(p) / 4
	return len(p), nil
}

func (d device) probe(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	var m meter
	err := d.stream(ctx, &m)
	if err != context.DeadlineExceeded {
		return err
	}
	fmt.Printf("probe: frames=%d peak=%d rms=%.1f\n", m.frames, m.peak, math.Sqrt(m.power/float64(max(1, 2*m.frames))))
	if m.peak == 0 {
		return fmt.Errorf("no signal on %s; play music and check the playback device", d.node)
	}
	return nil
}

type amplifier struct {
	dst    io.Writer
	factor float64
}

func scale(db int) float64 { return math.Pow(10, float64(db)/20) }

func (a amplifier) Write(p []byte) (int, error) {
	out := make([]byte, len(p))
	for i := 0; i < len(p); i += 2 {
		x := float64(int16(binary.LittleEndian.Uint16(p[i:]))) * a.factor
		binary.LittleEndian.PutUint16(out[i:], uint16(int16(min(32767, max(-32768, math.Round(x))))))
	}
	return a.dst.Write(out)
}
