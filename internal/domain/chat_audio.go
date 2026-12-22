package domain

import "time"

// ChatAudioSettings configures the optional audio transcription capability
// for an audio file a user attaches to a chat turn: the "transcribe" tool
// of cmd/mcp-audio sends the file to an OpenAI-compatible
// /audio/transcriptions endpoint (for example IONOS Model Hub with
// openai/whisper-large-v3) and returns the transcript. Deliberately
// separate from ChatVisionSettings and from ChatEndpoint: it is a
// different model on a different (usually hosted) service.
type ChatAudioSettings struct {
	// TranscribeEnabled turns on the "transcribe" mcp-audio tool.
	TranscribeEnabled bool
	// TranscribeBaseURL is the endpoint's API root, for example
	// https://inference.de-txl.ionos.com/v1; the tool appends
	// /audio/transcriptions.
	TranscribeBaseURL string
	// TranscribeAPIKey is encrypted at rest (restapi handles
	// encryption/decryption, this struct just carries whatever string
	// it's given), same convention as ChatVisionSettings.CaptionAPIKey.
	TranscribeAPIKey string
	// TranscribeModel is the upstream model id, for example
	// openai/whisper-large-v3.
	TranscribeModel string

	UpdatedAt time.Time
}
