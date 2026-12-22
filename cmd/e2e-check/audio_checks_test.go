package main

import (
	"encoding/binary"
	"testing"
)

func TestTestAudioWAV_IsAValidOneSecondMono16kWAV(t *testing.T) {
	wav := testAudioWAV()
	if len(wav) != 44+16000*2 {
		t.Fatalf("expected a 44-byte header plus 1s of 16-bit samples, got %d bytes", len(wav))
	}
	if string(wav[0:4]) != "RIFF" || string(wav[8:16]) != "WAVEfmt " || string(wav[36:40]) != "data" {
		t.Errorf("unexpected chunk markers: %q %q %q", wav[0:4], wav[8:16], wav[36:40])
	}
	if got := binary.LittleEndian.Uint32(wav[4:8]); got != uint32(len(wav)-8) {
		t.Errorf("RIFF size = %d, want %d", got, len(wav)-8)
	}
	if got := binary.LittleEndian.Uint16(wav[20:22]); got != 1 {
		t.Errorf("format = %d, want 1 (PCM)", got)
	}
	if got := binary.LittleEndian.Uint16(wav[22:24]); got != 1 {
		t.Errorf("channels = %d, want 1", got)
	}
	if got := binary.LittleEndian.Uint32(wav[24:28]); got != 16000 {
		t.Errorf("sample rate = %d, want 16000", got)
	}
	if got := binary.LittleEndian.Uint16(wav[34:36]); got != 16 {
		t.Errorf("bits per sample = %d, want 16", got)
	}
	if got := binary.LittleEndian.Uint32(wav[40:44]); got != 16000*2 {
		t.Errorf("data size = %d, want %d", got, 16000*2)
	}
	var peak int16
	for i := 44; i+1 < len(wav); i += 2 {
		if s := int16(binary.LittleEndian.Uint16(wav[i:])); s > peak {
			peak = s
		}
	}
	if peak < 1000 {
		t.Errorf("expected an audible tone, peak amplitude was %d", peak)
	}
}
