package main

import (
	"context"
	"log"
	"net/http"
	"sync"
	"time"

	"searchengine/internal/adapters/httpchat"
	"searchengine/internal/adapters/httpgpumode"
	"searchengine/internal/adapters/mcpclient"
	"searchengine/internal/adapters/restapi"
	"searchengine/internal/adapters/settingscrypto"
	"searchengine/internal/application"
	"searchengine/internal/bootstrap"
	"searchengine/internal/domain"
)

// gpuModeCachePollInterval mirrors settingsPollInterval's own reasoning --
// keeps GPUModeService.CachedMode() (handleChat's per-turn check) cheap,
// refreshed in the background rather than a live network call per turn.
const gpuModeCachePollInterval = 10 * time.Second

func main() {
	ctx := context.Background()
	repo, driver, err := bootstrap.OpenDB(ctx)
	if err != nil {
		log.Fatal(err)
	}
	defer repo.Close()

	settings := domain.NewTuningSettings(0.5, domain.DefaultBM25K1, domain.DefaultBM25B)
	opSettings := domain.DefaultOperationalSettings()
	overrides := domain.DefaultRankingOverrides()
	corpusStats := domain.NewCorpusStatsCache(0, 1)
	vocabulary := domain.NewVocabularyCache(nil)

	// Each does its own independent blocking DB round-trip -- run
	// concurrently so startup latency is the slowest one, not their sum.
	// Embedder construction needs opSettings already synced, so it can't
	// join this batch.
	var wg sync.WaitGroup
	wg.Add(3)
	go func() {
		defer wg.Done()
		bootstrap.SyncSettings(ctx, repo, settings, opSettings, overrides, repo, repo)
	}()
	go func() { defer wg.Done(); bootstrap.SyncCorpusStats(ctx, repo, corpusStats) }()
	go func() { defer wg.Done(); bootstrap.SyncVocabulary(ctx, repo, vocabulary) }()
	wg.Wait()

	settingsEncryptionKey, err := settingscrypto.ParseKey(bootstrap.GetEnv("SETTINGS_ENCRYPTION_KEY", ""))
	if err != nil {
		log.Fatal(err)
	}
	endpoints := bootstrap.LoadEmbeddingEndpoints(ctx, repo, settingsEncryptionKey)
	embedders := bootstrap.NewEmbedders(opSettings.Get().EmbeddingHashEnabled, endpoints)
	// Attempt to enable Postgres pgvector ANN search -- a no-op on
	// SQLite/MySQL, never fatal (falls back to SampleEmbeddings). Must run
	// after embedders are constructed, since each provider's vector
	// column is sized to its own Dimensions().
	repo.EnableANN(ctx, bootstrap.EmbedderDimensions(embedders))

	searchSvc := application.NewHybridAsSearchService(repo, embedders, settings, opSettings, overrides, corpusStats, vocabulary)

	// internalSearchAPIKey is unset by default, meaning the /search
	// internal-key bypass doesn't exist at all. An admin opts in via
	// SEARCH_INTERNAL_API_KEY, letting a trusted local caller (e.g. a
	// SearXNG engine plugin) call /search without a session.
	internalSearchAPIKey := bootstrap.GetEnv("SEARCH_INTERNAL_API_KEY", "")
	// internalVisionAPIKey is the same bypass mechanism, deliberately a
	// separate key/env var -- see restapi.Config.InternalVisionAPIKey's
	// doc comment for why. Handed to ChatService too, so it can pass the
	// identical value to cmd/mcp-vision as CHAT_VISION_INTERNAL_API_KEY.
	internalVisionAPIKey := bootstrap.GetEnv("CHAT_VISION_INTERNAL_API_KEY", "")
	// chatVision decrypts CaptionAPIKey live per chat turn -- see
	// bootstrap.DecryptingChatVisionStore's doc comment for why this can't
	// just be repo directly.
	chatVision := bootstrap.NewDecryptingChatVisionStore(repo, settingsEncryptionKey)
	// chatModels decrypts every chat model row's own APIKey live per chat
	// turn -- the admin API seals it on save, so ChatService reading repo
	// directly would send the ciphertext as the Bearer token. Replaces the
	// former single-row DecryptingChatEndpointStore now that ChatEndpoint
	// has been promoted into ChatModel (see domain.ChatModel's own doc
	// comment): every row, including the one flagged IsDefault, now has
	// its own sealed APIKey to decrypt, not just a single shared one.
	chatModels := bootstrap.NewDecryptingChatModelStore(repo, settingsEncryptionKey)
	// gpuMode decrypts ControlAPIKey live on every call -- same reasoning
	// as chatVision above.
	gpuMode := bootstrap.NewDecryptingGPUModeStore(repo, settingsEncryptionKey)
	gpuModeService := application.NewGPUModeService(gpuMode, httpgpumode.New(), repo)
	// Keeps CachedMode() (handleChat's per-turn availability check) cheap
	// -- see GPUModeService.RefreshCache's own doc comment. Runs
	// regardless of whether the feature is currently enabled: cheap when
	// off (one fast DB read per tick), and picks up an admin enabling it
	// live without a restart.
	bootstrap.PollRefresh(ctx, gpuModeCachePollInterval, func() { gpuModeService.RefreshCache(ctx) })

	// mcpServers/userMCPServers decrypt an "http"-transport server's APIKey
	// live per chat turn -- same reasoning as chatEndpoints/chatVision
	// above (see bootstrap.DecryptingMCPServerStore's doc comment).
	mcpServers := bootstrap.NewDecryptingMCPServerStore(repo, settingsEncryptionKey)
	userMCPServers := bootstrap.NewDecryptingUserMCPServerStore(repo, settingsEncryptionKey)
	chatService := application.NewChatService(httpchat.New(), mcpServers, mcpclient.New(), repo, userMCPServers, chatModels, application.VisionConfig{Settings: chatVision, InternalAPIKey: internalVisionAPIKey})
	// Every turn uses the one chat model an administrator activated (read
	// from the shared DB; switched via cmd/admin) ...
	chatService.SetActiveChatModelStore(repo)
	// ... and self-heals the GPU host's single chat backend if it serves
	// another one.
	chatService.SetChatModelEnsurer(gpuModeService)
	// The audio transcription settings (decrypting the API key live, same
	// reasoning as chatVision above) go to cmd/mcp-audio as env vars.
	chatService.SetChatAudioStore(bootstrap.NewDecryptingChatAudioStore(repo, settingsEncryptionKey))

	handler := restapi.New(restapi.Config{
		Search:         searchSvc,
		OpSettings:     opSettings,
		Health:         repo,
		Sessions:       repo,
		Agents:         repo,
		Users:          repo,
		UserMCPServers: repo,
		// Not for the admin CRUD API (search-server never mounts RoutesAdmin) --
		// needed so /mcp-relay/{id} (served only here, see RoutesSearch) can find
		// an admin-configured Kind=relay row too, not just a self-service one; see
		// relayAuthedServer/findRelayServer in mcp_relay.go.
		MCPServers:           repo,
		Files:                repo,
		Chats:                repo,
		InternalSearchAPIKey: internalSearchAPIKey,
		SemanticMatcher:      repo,
		EmbeddingRepo:        repo,
		Embedders:            embedders,
		InternalVisionAPIKey: internalVisionAPIKey,
		Chat:                 chatService,
		GPUModeService:       gpuModeService,
		// Needed to decrypt a relay row's sealed API key before comparing it
		// against the host-agent's plaintext bearer token (see
		// relayAuthedServer) -- without it, any relay row's auth check
		// always fails once SETTINGS_ENCRYPTION_KEY is actually configured.
		SettingsEncryptionKey: settingsEncryptionKey,
	})

	addr := bootstrap.GetEnv("SEARCH_LISTEN_ADDR", "127.0.0.1:8080")
	log.Printf("Search server running on %s (DB: %s)", addr, driver)
	log.Fatal(http.ListenAndServe(addr, handler.RoutesSearch()))
}
