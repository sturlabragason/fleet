package pomodoro

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"math"
	"os"
	"path/filepath"

	"github.com/sturlabragason/fleet/internal/fsx"
)

const (
	bellRate = 22050 // samples a second, mono 16-bit
	bellSecs = 4
	bellPeak = 0.35 // of full scale: a soft chime, not an alarm
)

// bellPartials are a singing bowl's: inharmonic overtones that die away
// faster the higher they are, each paired with a near twin for the beat.
var bellPartials = []struct{ hz, amp, decay float64 }{
	{392, 1, 1.4}, {394.5, 0.6, 1.3},
	{1082, 0.45, 0.8}, {1085, 0.3, 0.7},
	{2117, 0.2, 0.45}, {3500, 0.08, 0.25},
}

// Bell is a short meditation-bell chime as a WAV file, synthesised here so
// fleet ships no sound file.
func Bell() []byte {
	n := bellRate * bellSecs
	pcm := make([]int16, n)
	var total float64
	for _, p := range bellPartials {
		total += p.amp
	}
	for i := range pcm {
		t := float64(i) / bellRate
		v := 0.0
		for _, p := range bellPartials {
			v += p.amp * math.Exp(-t/p.decay) * math.Sin(2*math.Pi*p.hz*t)
		}
		attack := min(t/0.004, 1) // 4 ms, so the strike does not click
		pcm[i] = int16(v / total * attack * bellPeak * math.MaxInt16)
	}
	var b bytes.Buffer
	data := uint32(n * 2)
	b.WriteString("RIFF")
	_ = binary.Write(&b, binary.LittleEndian, 36+data) // bytes.Buffer writes never fail
	b.WriteString("WAVEfmt ")
	for _, v := range []any{uint32(16), uint16(1), uint16(1), uint32(bellRate), uint32(bellRate * 2), uint16(2), uint16(16)} {
		_ = binary.Write(&b, binary.LittleEndian, v) // fmt chunk: PCM, mono, 16-bit
	}
	b.WriteString("data")
	_ = binary.Write(&b, binary.LittleEndian, data)
	_ = binary.Write(&b, binary.LittleEndian, pcm)
	return b.Bytes()
}

// BellFile writes Bell to home once and returns its path, for a player
// that takes a file.
func BellFile(home string) (string, error) {
	p := filepath.Join(home, "pomodoro-bell.wav")
	if _, err := os.Stat(p); err == nil {
		return p, nil
	}
	if err := os.MkdirAll(home, 0o700); err != nil {
		return "", fmt.Errorf("bell home: %w", err)
	}
	if err := fsx.WriteFile(p, Bell(), 0o600); err != nil {
		return "", fmt.Errorf("write bell: %w", err)
	}
	return p, nil
}
