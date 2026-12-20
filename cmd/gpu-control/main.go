// Command gpu-control is a root-privileged HTTP control service that
// runs only on gpu.mo-sys.de -- never on se.mo-sys.de, and never exposed
// by any nginx/public interface. It switches the shared H200 GPU between
// its normal chat role (vllm-chat.service) and image/video generation
// (comfyui.service, running LTX-2.5), since both can't fit in VRAM at
// once. vllm-embed.service (search/indexing's own embedding model) is
// deliberately never touched here -- it stays running in both modes, so
// search/indexing keeps working regardless of chat/vision state.
//
// Reached only by searchengine's own internal/adapters/httpgpumode
// client (a later PR), over the private LAN, authenticated by a shared
// X-Internal-Token (GPU_CONTROL_TOKEN, generated once and stored in both
// this host's /etc/searchengine/gpu-control.env and searchengine's own
// admin-configured GPU mode settings). Binds the private-LAN interface
// explicitly (GPU_CONTROL_LISTEN_ADDR, default 10.7.226.30:8002), never
// 0.0.0.0 -- see packaging/gpu-control/README.md for the full deployment
// picture, including why no firewall change is needed.
//
// Unit names come only from compile-time constants (vllm-chat.service,
// comfyui.service) and the operator's own env config
// (GPU_CONTROL_CHAT_MODELS), never from a request body -- POST
// /gpu/api/mode selects one of two known transitions and POST
// /gpu/api/chat-model selects a registry key, executed via a fixed
// systemctl argv with no shell involved (see controller.go's
// realUnitRunner). Only one chat backend runs at a time.
package main

import (
	"context"
	"log"
	"net/http"
	"strconv"
	"time"

	"searchengine/internal/bootstrap"
)

const (
	chatUnit  = "vllm-chat.service"
	comfyUnit = "comfyui.service"

	defaultStateFile = "/var/lib/searchengine-gpu-control/state.json"

	defaultListenAddr    = "10.7.226.30:8002"
	defaultSwitchTimeout = 300 * time.Second
	defaultPollInterval  = 2 * time.Second
	// defaultDeadGrace and deadPolls: waitReady aborts early once a target
	// unit has been failed/inactive for deadPolls consecutive polls, but only
	// after defaultDeadGrace since the start (a unit may briefly be
	// activating).
	defaultDeadGrace = 10 * time.Second
	deadPolls        = 2

	defaultComfyReadyURL = "http://127.0.0.1:8188/system_stats"
	defaultVLLMReadyURL  = "http://10.7.226.30:8001/v1/models"
)

func main() {
	token := bootstrap.GetEnv("GPU_CONTROL_TOKEN", "")
	if token == "" {
		log.Fatal("GPU_CONTROL_TOKEN must be set -- refusing to start a root-privileged control service with no auth")
	}
	addr := bootstrap.GetEnv("GPU_CONTROL_LISTEN_ADDR", defaultListenAddr)
	switchTimeoutSeconds := envInt("GPU_CONTROL_SWITCH_TIMEOUT_SECONDS", int(defaultSwitchTimeout/time.Second))
	comfyReadyURL := bootstrap.GetEnv("GPU_CONTROL_COMFY_READY_URL", defaultComfyReadyURL)
	vllmReadyURL := bootstrap.GetEnv("GPU_CONTROL_VLLM_READY_URL", defaultVLLMReadyURL)
	vllmAPIKey := bootstrap.GetEnv("GPU_CONTROL_VLLM_API_KEY", "")
	registry, err := buildRegistry(
		bootstrap.GetEnv("GPU_CONTROL_CHAT_MODELS", ""),
		bootstrap.GetEnv("GPU_CONTROL_DEFAULT_CHAT_MODEL", ""))
	if err != nil {
		log.Fatalf("invalid chat model config: %v", err)
	}
	var state stateStore
	if len(registry) > 0 {
		state = fileStateStore{path: bootstrap.GetEnv("GPU_CONTROL_STATE_FILE", defaultStateFile)}
	}

	c := NewController(ControllerConfig{
		ChatUnit:      chatUnit,
		ChatModels:    registry,
		State:         state,
		ComfyUnit:     comfyUnit,
		ComfyReadyURL: comfyReadyURL,
		VLLMReadyURL:  vllmReadyURL,
		VLLMAPIKey:    vllmAPIKey,
		SwitchTimeout: time.Duration(switchTimeoutSeconds) * time.Second,
		PollInterval:  defaultPollInterval,
	})

	startupCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	c.DetectInitialMode(startupCtx)
	cancel()

	log.Printf("gpu-control running on %s", addr)
	log.Fatal(http.ListenAndServe(addr, newMux(c, token)))
}

// envInt mirrors bootstrap.GetEnv's own "env var, falling back to a
// default" convention for an int, the same way cmd/mcp-sandbox's
// envBool/envDuration do for their own types -- an unset or unparseable
// value is silently treated as unset (falls back) rather than crashing
// startup over a typo'd env var.
func envInt(key string, fallback int) int {
	v, err := strconv.Atoi(bootstrap.GetEnv(key, ""))
	if err != nil {
		return fallback
	}
	return v
}
