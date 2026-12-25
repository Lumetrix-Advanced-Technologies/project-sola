package speech

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"math"
)

// Rate is the sample rate of every prompt the gateway plays: Asterisk's "wav" format is 8 kHz 16-bit mono signed
// linear, which it transcodes to the trunk's G.711 without resampling.
const Rate = 8000

// DecodeWAV reads a PCM WAV (8- or 16-bit integer, 32-bit float, or G.711 µ-law / A-law; mono or multi-channel, mixed down) and returns
// its samples and rate. A streamed header (data size 0 or 0xFFFFFFFF, as espeak-ng --stdout writes) reads to the end.
func DecodeWAV(b []byte) ([]int16, int, error) {
	if len(b) < 12 || string(b[0:4]) != "RIFF" || string(b[8:12]) != "WAVE" {
		return nil, 0, errors.New("speech: not a RIFF/WAVE file")
	}
	var format, channels, bits uint16
	var rate uint32
	haveFmt := false
	p := 12
	for p+8 <= len(b) {
		id := string(b[p : p+4])
		size := int(binary.LittleEndian.Uint32(b[p+4 : p+8]))
		body := p + 8
		if id == "data" {
			end := body + size
			if size == 0 || size < 0 || end > len(b) || uint32(size) == 0xFFFFFFFF {
				end = len(b)
			}
			if !haveFmt {
				return nil, 0, errors.New("speech: WAV data before its format")
			}
			s, err := pcm(b[body:end], format, channels, bits)
			return s, int(rate), err
		}
		if body+size > len(b) {
			return nil, 0, errors.New("speech: truncated WAV chunk")
		}
		if id == "fmt " {
			if size < 16 {
				return nil, 0, errors.New("speech: short WAV format chunk")
			}
			format = binary.LittleEndian.Uint16(b[body:])
			channels = binary.LittleEndian.Uint16(b[body+2:])
			rate = binary.LittleEndian.Uint32(b[body+4:])
			bits = binary.LittleEndian.Uint16(b[body+14:])
			if format == 0xFFFE && size >= 26 { // WAVE_FORMAT_EXTENSIBLE: the sub-format's first two bytes
				format = binary.LittleEndian.Uint16(b[body+24:])
			}
			haveFmt = true
		}
		p = body + size + size%2
	}
	return nil, 0, errors.New("speech: WAV without data")
}

func pcm(d []byte, format, channels, bits uint16) ([]int16, error) {
	if channels == 0 || channels > 8 {
		return nil, fmt.Errorf("speech: %d channels", channels)
	}
	if (format == formatMuLaw || format == formatALaw) && bits == 8 {
		return g711(d, format, channels), nil
	}
	var width int
	switch {
	case format == 1 && bits == 16:
		width = 2
	case format == 1 && bits == 8:
		width = 1
	case format == 3 && bits == 32:
		width = 4
	default:
		return nil, fmt.Errorf("speech: WAV format %d with %d bits is not supported (PCM 8/16-bit, float 32-bit, G.711)", format, bits)
	}
	frame := width * int(channels)
	n := len(d) / frame
	out := make([]int16, n)
	for i := 0; i < n; i++ {
		sum := 0.0
		for c := 0; c < int(channels); c++ {
			o := i*frame + c*width
			switch width {
			case 2:
				sum += float64(int16(binary.LittleEndian.Uint16(d[o:])))
			case 1:
				sum += float64(int(d[o])-128) * 256
			case 4:
				sum += float64(math.Float32frombits(binary.LittleEndian.Uint32(d[o:]))) * 32767
			}
		}
		out[i] = clamp(sum / float64(channels))
	}
	return out, nil
}

// WAVE format tags of G.711 (what Asterisk records and a trunk carries).
const (
	formatALaw  = 6
	formatMuLaw = 7
)

// MuLawDecode is ITU-T G.711 µ-law to 16-bit linear.
func MuLawDecode(b byte) int16 {
	b = ^b
	sign, exponent, mantissa := b&0x80, (b>>4)&0x07, int(b&0x0F)
	magnitude := ((mantissa << 3) + 0x84) << exponent
	magnitude -= 0x84
	if sign != 0 {
		return int16(-magnitude)
	}
	return int16(magnitude)
}

// MuLawEncode is 16-bit linear to G.711 µ-law (the Sun reference algorithm).
func MuLawEncode(s int16) byte {
	const bias, clip = 0x84, 32635
	v, sign := int(s), byte(0)
	if v < 0 {
		v, sign = -v, 0x80
	}
	if v > clip {
		v = clip
	}
	v += bias
	exponent := 7
	for mask := 0x4000; v&mask == 0 && exponent > 0; mask >>= 1 {
		exponent--
	}
	mantissa := byte(v>>(exponent+3)) & 0x0F
	return ^(sign | byte(exponent)<<4 | mantissa)
}

func aLawDecode(b byte) int16 {
	b ^= 0x55
	exponent, magnitude := int(b>>4)&0x07, int(b&0x0F)<<4+8
	if exponent > 0 {
		magnitude = (magnitude + 0x100) << (exponent - 1)
	}
	if b&0x80 != 0 {
		return int16(magnitude)
	}
	return int16(-magnitude)
}

func g711(d []byte, format, channels uint16) []int16 {
	n := len(d) / int(channels)
	out := make([]int16, n)
	for i := range out {
		sum := 0.0
		for c := 0; c < int(channels); c++ {
			b := d[i*int(channels)+c]
			if format == formatMuLaw {
				sum += float64(MuLawDecode(b))
			} else {
				sum += float64(aLawDecode(b))
			}
		}
		out[i] = clamp(sum / float64(channels))
	}
	return out
}

func clamp(v float64) int16 {
	switch {
	case v > 32767:
		return 32767
	case v < -32768:
		return -32768
	}
	return int16(math.Round(v))
}

// Resample converts samples from one rate to another: a windowed-sinc low-pass at the lower Nyquist frequency (no
// aliasing when 22.05 kHz speech goes down to 8 kHz) and band-limited interpolation. Speech quality, not hi-fi.
func Resample(s []int16, from, to int) []int16 {
	if from == to || len(s) == 0 {
		return append([]int16(nil), s...)
	}
	ratio := float64(to) / float64(from)
	cutoff := math.Min(1, ratio) * 0.95 // of the input's Nyquist frequency
	const half = 16                     // taps on each side, in input samples (scaled for down-sampling)
	width := float64(half) / math.Min(1, ratio)
	n := int(float64(len(s)) * ratio)
	out := make([]int16, n)
	for i := range out {
		t := float64(i) / ratio // position in the input
		lo, hi := int(math.Ceil(t-width)), int(math.Floor(t+width))
		sum, wsum := 0.0, 0.0
		for k := lo; k <= hi; k++ {
			if k < 0 || k >= len(s) {
				continue
			}
			x := t - float64(k)
			w := sinc(x*cutoff) * cutoff * blackman(x/width)
			sum += float64(s[k]) * w
			wsum += w
		}
		if wsum != 0 {
			sum /= wsum
		}
		out[i] = clamp(sum)
	}
	return out
}

func sinc(x float64) float64 {
	if x == 0 {
		return 1
	}
	return math.Sin(math.Pi*x) / (math.Pi * x)
}

// blackman is the Blackman window on [-1, 1].
func blackman(x float64) float64 {
	if x <= -1 || x >= 1 {
		return 0
	}
	p := math.Pi * (x + 1)
	return 0.42 - 0.5*math.Cos(p) + 0.08*math.Cos(2*p)
}

// EncodeWAV writes 16-bit mono PCM at rate.
func EncodeWAV(s []int16, rate int) []byte {
	var b bytes.Buffer
	data := len(s) * 2
	b.WriteString("RIFF")
	_ = binary.Write(&b, binary.LittleEndian, uint32(36+data))
	b.WriteString("WAVEfmt ")
	for _, v := range []any{uint32(16), uint16(1), uint16(1), uint32(rate), uint32(rate * 2), uint16(2), uint16(16)} {
		_ = binary.Write(&b, binary.LittleEndian, v)
	}
	b.WriteString("data")
	_ = binary.Write(&b, binary.LittleEndian, uint32(data))
	_ = binary.Write(&b, binary.LittleEndian, s)
	return b.Bytes()
}

// EncodeMuLawWAV writes G.711 µ-law mono at rate: half the size of 16-bit PCM and exactly what a call carries (the
// recorded-call fixture, e2e/testdata/recorded-call).
func EncodeMuLawWAV(s []int16, rate int) []byte {
	var b bytes.Buffer
	data := len(s)
	pad := data % 2
	b.WriteString("RIFF")
	_ = binary.Write(&b, binary.LittleEndian, uint32(4+26+12+8+data+pad))
	b.WriteString("WAVEfmt ")
	for _, v := range []any{uint32(18), uint16(formatMuLaw), uint16(1), uint32(rate), uint32(rate), uint16(1), uint16(8), uint16(0)} {
		_ = binary.Write(&b, binary.LittleEndian, v)
	}
	b.WriteString("fact")
	_ = binary.Write(&b, binary.LittleEndian, []uint32{4, uint32(len(s))})
	b.WriteString("data")
	_ = binary.Write(&b, binary.LittleEndian, uint32(data))
	for _, v := range s {
		b.WriteByte(MuLawEncode(v))
	}
	if pad == 1 {
		b.WriteByte(0)
	}
	return b.Bytes()
}

// Seconds is the duration of samples at Rate.
func Seconds(s []int16) float64 { return float64(len(s)) / Rate }

// VoicedSeconds is how much of a recording carries sound: 20 ms frames whose RMS is above threshold (line silence
// and comfort noise stay far below 300 on a 16-bit scale).
func VoicedSeconds(s []int16, rate int, threshold float64) float64 {
	frame := rate / 50
	if frame == 0 {
		return 0
	}
	voiced := 0
	for i := 0; i+frame <= len(s); i += frame {
		sum := 0.0
		for _, v := range s[i : i+frame] {
			sum += float64(v) * float64(v)
		}
		if math.Sqrt(sum/float64(frame)) > threshold {
			voiced++
		}
	}
	return float64(voiced) * 0.02
}
