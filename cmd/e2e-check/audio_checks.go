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
// settings page. transcribe refuses outright when its own per-chat,
// per-tool Network access is off (the model is a hosted service), a choice
// a chat's tool_settings makes, not a page-level toggle -- see
// checkAudioTranscribeNetworkDisabled.

const (
	contentTypeWAV = "audio/wav"
	// transcribeToolName is the one tool cmd/mcp-audio exposes.
	transcribeToolName = "transcribe"
	// audioNetworkOffRefusalSubstring is the lower-cased text of
	// cmd/mcp-audio's Network-off refusal (networkOffMessage) that the
	// check below looks for.
	audioNetworkOffRefusalSubstring = "network access is off for this tool"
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
// the model, in an agent-less chat, to transcribe it with the transcribe
// tool. It passes when transcribe was called and reported no tool error --
// an empty transcript is fine, a tone has no speech. It skips when the tool
// reports it is not configured (Chat settings -> Audio -> Transcription).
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
		chatOptions{chatID: chatID})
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

// findTranscribeCatalogEntry fetches GET /chat/mcp-tools and returns the entry for
// mcp-audio's transcribe tool -- mirrors findSandboxRunPythonCatalogEntry/
// findVisionCaptionCatalogEntry in main.go.
func (c *client) findTranscribeCatalogEntry() (chatMCPToolCatalogEntry, error) {
	var tools []chatMCPToolCatalogEntry
	if _, err := c.getJSON(pathChatMCPTools, &tools); err != nil {
		return chatMCPToolCatalogEntry{}, err
	}
	for _, t := range tools {
		if t.ToolName == transcribeToolName && t.NetworkRelevant {
			return t, nil
		}
	}
	return chatMCPToolCatalogEntry{}, skip("no stdio MCP server exposing transcribe is configured on this deployment")
}

// checkAudioTranscribeNetworkDisabled proves domain.ChatToolSetting.NetworkEnabled=false is what
// makes transcribe refuse outright -- replacing what this check used to assert via the
// page-level Web toggle (removed; see checkSandboxPerToolNetworkDisabled's own doc comment in
// main.go for the sandbox's version of this same migration). Skips when transcription is not
// configured. Resets tool_settings back to null afterward so it doesn't affect any other check
// reusing the same pinned chat (in particular checkAudioTranscribe, which expects transcribe to
// run normally with no override set).
func (c *client) checkAudioTranscribeNetworkDisabled() error {
	if c.testChatID == "" {
		return skip(skipNoPinnedChat)
	}
	tool, err := c.findTranscribeCatalogEntry()
	if err != nil {
		return err
	}
	key := tool.ServerID + "/" + tool.ToolName

	chat, err := c.findPinnedChat(c.testChatID)
	if err != nil {
		return err
	}
	if _, err := c.patchJSON(pathAccountChats+"/"+c.testChatID, chatToolSettingsPatchBody(chat, map[string]any{
		key: map[string]any{"enabled": true, "network_enabled": false},
	}), nil); err != nil {
		return err
	}
	defer func() {
		_, _ = c.patchJSON(pathAccountChats+"/"+c.testChatID, chatToolSettingsPatchBody(chat, nil), nil)
	}()

	const filename = "e2e-check-audio-network-off.wav"
	if _, err := c.uploadFile(c.testChatID, filename, contentTypeWAV, testAudioWAV()); err != nil {
		return err
	}
	out, err := c.chatOnce(
		fmt.Sprintf("Use transcribe on the audio file named %s and tell me what it says.", filename),
		chatOptions{chatID: c.testChatID})
	if err != nil {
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
		if strings.Contains(strings.ToLower(tr.Err), audioNetworkOffRefusalSubstring) {
			refused = true
		}
	}
	if !called {
		return fmt.Errorf("expected transcribe to be called, got tool_results: %+v", out.ToolResults)
	}
	if !refused {
		return fmt.Errorf("expected transcribe to refuse with this chat's own transcribe network_enabled:false, got tool_results: %+v", out.ToolResults)
	}
	return nil
}
