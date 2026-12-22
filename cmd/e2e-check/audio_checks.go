package main

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"math"
	"strings"
)

// Checks for cmd/mcp-audio's "transcribe" tool: an uploaded audio file is
// turned into text by the transcription endpoint configured on the Chat
// settings page. The "audio" MCP server is gated by web search (the model is a
// hosted service), so every chat turn here that must reach it turns Web on.

const (
	contentTypeWAV = "audio/wav"
	// transcribeToolName is the one tool cmd/mcp-audio exposes.
	transcribeToolName = "transcribe"
	// webOffRefusalSubstring is the lower-cased text of cmd/mcp-audio's
	// Web-off refusal that the check below looks for.
	webOffRefusalSubstring = "internet access is switched off"
)

// testAudioWAV builds a small, valid WAV file: one second of a 440 Hz sine
// tone, 16 kHz mono, 16-bit PCM. It is generated in code so the check needs no
// fixture file. A speech model transcribes a pure tone as empty text or a
// stray filler word, which is why the checks below accept an empty transcript:
// they prove the whole path (file read, upload to the endpoint, response)
// works, not the model's accuracy.
func testAudioWAV() []byte {
	const (
		sampleRate    = 16000
		channels      = 1
		bitsPerSample = 16
		freq          = 440.0
		amplitude     = 0.3 * math.MaxInt16
	)
	samples := make([]int16, sampleRate)
	for i := range samples {
		samples[i] = int16(amplitude * math.Sin(2*math.Pi*freq*float64(i)/sampleRate))
	}
	dataLen := uint32(len(samples) * bitsPerSample / 8)
	var buf bytes.Buffer
	// A bytes.Buffer write never fails, so binary.Write's error is not checked.
	w := func(v any) { _ = binary.Write(&buf, binary.LittleEndian, v) }
	buf.WriteString("RIFF")
	w(36 + dataLen)
	buf.WriteString("WAVEfmt ")
	w(uint32(16))                                        // fmt chunk size
	w(uint16(1))                                         // PCM
	w(uint16(channels))                                  // mono
	w(uint32(sampleRate))                                // sample rate
	w(uint32(sampleRate * channels * bitsPerSample / 8)) // byte rate
	w(uint16(channels * bitsPerSample / 8))              // block align
	w(uint16(bitsPerSample))                             // bits per sample
	buf.WriteString("data")
	w(dataLen)
	w(samples)
	return buf.Bytes()
}

// checkAudioTranscribe attaches a generated WAV to the pinned chat and asks
// the model, in an agent-less chat with Web on, to transcribe it with the
// transcribe tool. It passes when transcribe was called and reported no tool
// error -- an empty transcript is fine, a tone has no speech. It skips when the
// tool reports it is not configured (Chat settings -> Audio -> Transcription).
func (c *client) checkAudioTranscribe() error {
	if c.testChatID == "" {
		return skip(skipNoPinnedChat)
	}
	return c.audioTranscribeInChat(c.testChatID, "e2e-check-audio.wav")
}

// audioTranscribeInChat is checkAudioTranscribe's body, taking the chat and
// filename so checkAudioServerFunctionality can reuse it on its own chat.
func (c *client) audioTranscribeInChat(chatID, filename string) error {
	if _, err := c.uploadFile(chatID, filename, contentTypeWAV, testAudioWAV()); err != nil {
		return err
	}
	out, err := c.chatOnce(
		fmt.Sprintf("List my files, then use transcribe on the audio file named %s and tell me what it says. If nothing is said, say so.", filename),
		chatOptions{chatID: chatID, webSearch: true})
	if err != nil {
		return err
	}
	var called bool
	for _, tr := range out.ToolResults {
		if tr.ToolName != transcribeToolName {
			continue
		}
		called = true
		if strings.Contains(tr.Err, notConfiguredSubstring) {
			return skip("transcribe is not configured on this deployment (Chat settings -> Audio -> Transcription)")
		}
		if tr.Err != "" {
			return fmt.Errorf("transcribe returned an error: %s", tr.Err)
		}
	}
	if !called {
		return fmt.Errorf("expected transcribe to be called, got tool_results: %+v", out.ToolResults)
	}
	return nil
}

// checkAudioServerFunctionality is buildMCPConnectivityChecks' own "mcp
// functionality: audio" case, the counterpart of checkVisionServerFunctionality:
// transcribe needs a real attached audio file, which the generic per-server
// check has none of, so this pins its own throwaway chat, runs the same
// transcription check, and deletes the chat again.
func (c *client) checkAudioServerFunctionality() error {
	var out pinnedChatResponse
	if _, err := c.postJSON(pathAccountChats, map[string]any{
		"title": "e2e-check-mcp-functionality-audio", "agent_id": "",
		"history": []map[string]string{{"role": "user", "content": smokeTestMessage}},
	}, &out); err != nil {
		return err
	}
	if out.ID == "" {
		return fmt.Errorf("expected a non-empty chat id, got %+v", out)
	}
	defer func() { _, _ = c.deleteRequest(pathAccountChats + "/" + out.ID) }()
	return c.audioTranscribeInChat(out.ID, "e2e-check-mcp-functionality.wav")
}

// checkAudioTranscribeRefusedWithWebOff proves transcribe, which sends the
// audio to a hosted model over the internet, does not run with Web off. The
// "audio" server row is gated by web search, so with Web off the tool is
// normally not offered at all and the model cannot call it: that is a skip with
// an explanation, not a failure. When the tool is offered anyway (for example
// the row is not gated on this deployment) and called, it must report the
// Web-off refusal. Skips too when transcription is not configured.
func (c *client) checkAudioTranscribeRefusedWithWebOff() error {
	if c.testChatID == "" {
		return skip(skipNoPinnedChat)
	}
	const filename = "e2e-check-audio-weboff.wav"
	if _, err := c.uploadFile(c.testChatID, filename, contentTypeWAV, testAudioWAV()); err != nil {
		return err
	}
	out, err := c.chatOnce(
		fmt.Sprintf("Use transcribe on the audio file named %s and tell me what it says.", filename),
		chatOptions{chatID: c.testChatID, webSearch: false})
	if err != nil {
		// With Web off the gated audio server is not offered, so a model asked to use a tool it does not
		// have may answer nothing at all. That says nothing about the Web-off refusal.
		if strings.Contains(err.Error(), "empty answer") {
			return skip("the model gave no answer without the transcribe tool -- expected, the audio server is gated by web search")
		}
		return err
	}
	var called, refused bool
	for _, tr := range out.ToolResults {
		if tr.ToolName != transcribeToolName {
			continue
		}
		called = true
		if strings.Contains(tr.Err, notConfiguredSubstring) {
			return skip("transcribe is not configured on this deployment (Chat settings -> Audio -> Transcription)")
		}
		if strings.Contains(strings.ToLower(tr.Err), webOffRefusalSubstring) {
			refused = true
		}
	}
	if !called {
		return skip("transcribe was not offered or not called with Web off -- expected, the audio server is gated by web search")
	}
	if !refused {
		return fmt.Errorf("expected transcribe to refuse with Web off, got tool_results: %+v", out.ToolResults)
	}
	return nil
}
