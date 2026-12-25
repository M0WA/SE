package sqlrepo_test

import (
	"context"
	"testing"
	"time"

	"searchengine/internal/domain"
)

// TestRepository_ClosedDatabaseErrorBranches is a broad sweep, following the
// same "close the repository first, then force the method's very first DB
// call to fail" pattern TestChatStoreMethods_DatabaseErrorBranches/
// TestSaveDocument_PreparingEmbeddingUpsertStatementErrorPropagates/
// TestTopSemanticMatches_TransactionStartFailureIsReportedAsError already
// use elsewhere in this package -- covering, in one place, every remaining
// method whose only uncovered branch is "the first query/exec against the
// database fails and gets wrapped," across the CRUD surfaces this package
// exposes (crawl jobs, document jobs, overview metrics, uploaded files,
// sessions, users, chat models, embedding endpoints, chat
// vision/audio/GPU-mode settings, MCP servers, user MCP servers, agents and
// scheduled crawls). A closed *sql.DB makes every call below fail the same
// way (sql.ErrConnDone from the pool), so each subtest only asserts an error
// came back, not any particular message.
func TestRepository_ClosedDatabaseErrorBranches(t *testing.T) {
	ctx := context.Background()
	repo := newTestRepo(t)
	if err := repo.Close(); err != nil {
		t.Fatalf("closing repo: %v", err)
	}

	t.Run("chats", func(t *testing.T) {
		if _, err := repo.ListChats(ctx, "u"); err == nil {
			t.Error("ListChats: expected an error")
		}
		if _, err := repo.CreateChat(ctx, domain.PersistedChat{OwnerUserID: "u"}); err == nil {
			t.Error("CreateChat: expected an error")
		}
		if err := repo.UpdateChat(ctx, domain.PersistedChat{ID: "x", OwnerUserID: "u"}); err == nil {
			t.Error("UpdateChat: expected an error")
		}
		if err := repo.DeleteChat(ctx, "u", "x"); err == nil {
			t.Error("DeleteChat: expected an error")
		}
	})

	t.Run("crawl jobs", func(t *testing.T) {
		if _, err := repo.Create(ctx, domain.CrawlJobRequest{}); err == nil {
			t.Error("Create: expected an error")
		}
		if err := repo.MarkRunning(ctx, "x"); err == nil {
			t.Error("MarkRunning: expected an error")
		}
		if err := repo.AppendPage(ctx, "x", domain.CrawlPageEvent{}); err == nil {
			t.Error("AppendPage: expected an error")
		}
		if err := repo.MarkDone(ctx, "x"); err == nil {
			t.Error("MarkDone: expected an error")
		}
		if err := repo.MarkFailed(ctx, "x", context.Canceled); err == nil {
			t.Error("MarkFailed: expected an error")
		}
		if err := repo.MarkCancelled(ctx, "x"); err == nil {
			t.Error("MarkCancelled: expected an error")
		}
		if _, err := repo.Get(ctx, "x"); err == nil {
			t.Error("Get: expected an error")
		}
		if _, err := repo.List(ctx); err == nil {
			t.Error("List: expected an error")
		}
		if _, err := repo.ListActive(ctx); err == nil {
			t.Error("ListActive: expected an error")
		}
		if err := repo.PruneCrawlJobs(ctx, 10); err == nil {
			t.Error("PruneCrawlJobs: expected an error")
		}
		if _, err := repo.DeleteEndedCrawlJobs(ctx); err == nil {
			t.Error("DeleteEndedCrawlJobs: expected an error")
		}
	})

	t.Run("document jobs", func(t *testing.T) {
		if _, err := repo.CreateDocumentJob(ctx, "f", "text/plain", 1, domain.DocumentJobSourceUpload, true); err == nil {
			t.Error("CreateDocumentJob: expected an error")
		}
		if err := repo.MarkDocumentJobRunning(ctx, "x"); err == nil {
			t.Error("MarkDocumentJobRunning: expected an error")
		}
		if err := repo.MarkDocumentJobDone(ctx, "x", "doc", 1); err == nil {
			t.Error("MarkDocumentJobDone: expected an error")
		}
		if err := repo.MarkDocumentJobFailed(ctx, "x", context.Canceled); err == nil {
			t.Error("MarkDocumentJobFailed: expected an error")
		}
		if _, err := repo.GetDocumentJob(ctx, "x"); err == nil {
			t.Error("GetDocumentJob: expected an error")
		}
		if _, err := repo.ListDocumentJobs(ctx); err == nil {
			t.Error("ListDocumentJobs: expected an error")
		}
		if err := repo.DeleteDocumentJob(ctx, "x"); err == nil {
			t.Error("DeleteDocumentJob: expected an error")
		}
	})

	t.Run("overview metrics", func(t *testing.T) {
		since := time.Now().Add(-time.Hour)
		if _, err := repo.CrawlJobOutcomes(ctx, since); err == nil {
			t.Error("CrawlJobOutcomes: expected an error")
		}
		if _, err := repo.DailyFetchOutcomes(ctx, since); err == nil {
			t.Error("DailyFetchOutcomes: expected an error")
		}
		if _, err := repo.DocumentsIndexedByDay(ctx, since); err == nil {
			t.Error("DocumentsIndexedByDay: expected an error")
		}
		if _, err := repo.DailyFetchDuration(ctx, since); err == nil {
			t.Error("DailyFetchDuration: expected an error")
		}
		if _, _, _, err := repo.PageRankHistogram(ctx); err == nil {
			t.Error("PageRankHistogram: expected an error")
		}
	})

	t.Run("uploaded files", func(t *testing.T) {
		if _, err := repo.ListFiles(ctx, "u"); err == nil {
			t.Error("ListFiles: expected an error")
		}
		if _, err := repo.ListFilesForChat(ctx, "u", "c"); err == nil {
			t.Error("ListFilesForChat: expected an error")
		}
		if _, err := repo.SaveFile(ctx, "u", "c", "f", "text/plain", []byte("x")); err == nil {
			t.Error("SaveFile: expected an error")
		}
		if _, _, err := repo.GetFile(ctx, "u", "x"); err == nil {
			t.Error("GetFile: expected an error")
		}
		if err := repo.DeleteFile(ctx, "u", "x"); err == nil {
			t.Error("DeleteFile: expected an error")
		}
	})

	t.Run("sessions", func(t *testing.T) {
		if err := repo.CreateSession(ctx, "tok", time.Now().Add(time.Hour), "admin", ""); err == nil {
			t.Error("CreateSession: expected an error")
		}
		if _, _, _, err := repo.ValidSession(ctx, "tok"); err == nil {
			t.Error("ValidSession: expected an error")
		}
		if err := repo.RevokeSession(ctx, "tok"); err == nil {
			t.Error("RevokeSession: expected an error")
		}
		if err := repo.RevokeSessionsForUser(ctx, "user1"); err == nil {
			t.Error("RevokeSessionsForUser: expected an error")
		}
	})

	t.Run("users", func(t *testing.T) {
		if _, err := repo.ListUsers(ctx); err == nil {
			t.Error("ListUsers: expected an error")
		}
		if _, err := repo.GetUser(ctx, "x"); err == nil {
			t.Error("GetUser: expected an error")
		}
		if _, err := repo.GetUserByUsername(ctx, "x"); err == nil {
			t.Error("GetUserByUsername: expected an error")
		}
		if err := repo.CreateUser(ctx, domain.User{ID: "x", Username: "x"}); err == nil {
			t.Error("CreateUser: expected an error")
		}
		if err := repo.UpdateUser(ctx, domain.User{ID: "x"}); err == nil {
			t.Error("UpdateUser: expected an error")
		}
		if err := repo.DeleteUser(ctx, "x"); err == nil {
			t.Error("DeleteUser: expected an error")
		}
	})

	t.Run("chat models", func(t *testing.T) {
		if _, err := repo.ListChatModels(ctx); err == nil {
			t.Error("ListChatModels: expected an error")
		}
		if err := repo.CreateChatModel(ctx, domain.ChatModel{ID: "x"}); err == nil {
			t.Error("CreateChatModel: expected an error")
		}
		if err := repo.UpdateChatModel(ctx, domain.ChatModel{ID: "x"}); err == nil {
			t.Error("UpdateChatModel: expected an error")
		}
		if err := repo.DeleteChatModel(ctx, "x"); err == nil {
			t.Error("DeleteChatModel: expected an error")
		}
	})

	t.Run("embedding endpoints", func(t *testing.T) {
		if err := repo.CreateEmbeddingEndpoint(ctx, domain.EmbeddingHTTPEndpoint{ID: "x"}); err == nil {
			t.Error("CreateEmbeddingEndpoint: expected an error")
		}
		if _, err := repo.GetEmbeddingEndpoint(ctx, "x"); err == nil {
			t.Error("GetEmbeddingEndpoint: expected an error")
		}
		if _, err := repo.ListEmbeddingEndpoints(ctx); err == nil {
			t.Error("ListEmbeddingEndpoints: expected an error")
		}
		if err := repo.UpdateEmbeddingEndpoint(ctx, domain.EmbeddingHTTPEndpoint{ID: "x"}); err == nil {
			t.Error("UpdateEmbeddingEndpoint: expected an error")
		}
		if err := repo.DeleteEmbeddingEndpoint(ctx, "x"); err == nil {
			t.Error("DeleteEmbeddingEndpoint: expected an error")
		}
	})

	t.Run("chat endpoint and settings", func(t *testing.T) {
		if _, err := repo.GetDefaultChatModel(ctx); err == nil {
			t.Error("GetDefaultChatModel: expected an error")
		}
		if _, err := repo.GetChatVisionSettings(ctx); err == nil {
			t.Error("GetChatVisionSettings: expected an error")
		}
		if err := repo.SetChatVisionSettings(ctx, domain.ChatVisionSettings{}); err == nil {
			t.Error("SetChatVisionSettings: expected an error")
		}
		if _, err := repo.GetGPUModeSettings(ctx); err == nil {
			t.Error("GetGPUModeSettings: expected an error")
		}
		if err := repo.SetGPUModeSettings(ctx, domain.GPUModeSettings{}); err == nil {
			t.Error("SetGPUModeSettings: expected an error")
		}
	})

	t.Run("mcp servers", func(t *testing.T) {
		if _, err := repo.ListMCPServers(ctx); err == nil {
			t.Error("ListMCPServers: expected an error")
		}
		if err := repo.CreateMCPServer(ctx, domain.MCPServer{ID: "x"}); err == nil {
			t.Error("CreateMCPServer: expected an error")
		}
		if err := repo.UpdateMCPServer(ctx, domain.MCPServer{ID: "x"}); err == nil {
			t.Error("UpdateMCPServer: expected an error")
		}
		if err := repo.DeleteMCPServer(ctx, "x"); err == nil {
			t.Error("DeleteMCPServer: expected an error")
		}
		if _, err := repo.ListUserMCPServers(ctx, "u"); err == nil {
			t.Error("ListUserMCPServers: expected an error")
		}
		if err := repo.CreateUserMCPServer(ctx, "u", domain.MCPServer{ID: "x"}); err == nil {
			t.Error("CreateUserMCPServer: expected an error")
		}
		if err := repo.UpdateUserMCPServer(ctx, "u", domain.MCPServer{ID: "x"}); err == nil {
			t.Error("UpdateUserMCPServer: expected an error")
		}
		if err := repo.DeleteUserMCPServer(ctx, "u", "x"); err == nil {
			t.Error("DeleteUserMCPServer: expected an error")
		}
	})

	t.Run("agents", func(t *testing.T) {
		if _, err := repo.ListAgents(ctx); err == nil {
			t.Error("ListAgents: expected an error")
		}
		if err := repo.CreateAgent(ctx, domain.Agent{ID: "x"}); err == nil {
			t.Error("CreateAgent: expected an error")
		}
		if err := repo.UpdateAgent(ctx, domain.Agent{ID: "x"}); err == nil {
			t.Error("UpdateAgent: expected an error")
		}
		if err := repo.DeleteAgent(ctx, "x"); err == nil {
			t.Error("DeleteAgent: expected an error")
		}
	})

	t.Run("scheduled crawls", func(t *testing.T) {
		if err := repo.CreateScheduledCrawl(ctx, domain.ScheduledCrawl{ID: "x"}); err == nil {
			t.Error("CreateScheduledCrawl: expected an error")
		}
		if _, err := repo.GetScheduledCrawl(ctx, "x"); err == nil {
			t.Error("GetScheduledCrawl: expected an error")
		}
		if _, _, err := repo.ScheduledCrawlByJobID(ctx, "job"); err == nil {
			t.Error("ScheduledCrawlByJobID: expected an error")
		}
		if _, err := repo.ListScheduledCrawls(ctx); err == nil {
			t.Error("ListScheduledCrawls: expected an error")
		}
		if err := repo.UpdateScheduledCrawl(ctx, domain.ScheduledCrawl{ID: "x"}); err == nil {
			t.Error("UpdateScheduledCrawl: expected an error")
		}
		if err := repo.DeleteScheduledCrawl(ctx, "x"); err == nil {
			t.Error("DeleteScheduledCrawl: expected an error")
		}
		if _, err := repo.DueScheduledCrawls(ctx, time.Now()); err == nil {
			t.Error("DueScheduledCrawls: expected an error")
		}
		if err := repo.MarkScheduledCrawlRun(ctx, "x", time.Now(), time.Now(), true, false, 1, "job"); err == nil {
			t.Error("MarkScheduledCrawlRun: expected an error")
		}
		if err := repo.RunScheduledCrawlNow(ctx, "x", time.Now()); err == nil {
			t.Error("RunScheduledCrawlNow: expected an error")
		}
		if err := repo.SetScheduledCrawlEnabled(ctx, "x", true); err == nil {
			t.Error("SetScheduledCrawlEnabled: expected an error")
		}
		if _, err := repo.ResetStaleInProgress(ctx); err == nil {
			t.Error("ResetStaleInProgress: expected an error")
		}
	})

	t.Run("document repository surface", func(t *testing.T) {
		if _, err := repo.DocumentIDsNeedingReindex(ctx, "", 1, 10); err == nil {
			t.Error("DocumentIDsNeedingReindex: expected an error")
		}
		if _, err := repo.CountDocumentsBelowTokenizerVersion(ctx, 1); err == nil {
			t.Error("CountDocumentsBelowTokenizerVersion: expected an error")
		}
		if _, _, _, err := repo.ReindexDocument(ctx, "x", 1, 2); err == nil {
			t.Error("ReindexDocument: expected an error")
		}
		if _, err := repo.ResolvePendingLinks(ctx); err == nil {
			t.Error("ResolvePendingLinks: expected an error")
		}
		if _, err := repo.PostingsForTerm(ctx, "term", 10); err == nil {
			t.Error("PostingsForTerm: expected an error")
		}
		if _, err := repo.PostingsForTerms(ctx, []string{"term"}); err == nil {
			t.Error("PostingsForTerms: expected an error")
		}
		if _, _, err := repo.CorpusStats(ctx); err == nil {
			t.Error("CorpusStats: expected an error")
		}
		if _, _, _, err := repo.PageRankDistribution(ctx); err == nil {
			t.Error("PageRankDistribution: expected an error")
		}
		if _, err := repo.TableRowCounts(ctx); err == nil {
			t.Error("TableRowCounts: expected an error")
		}
		if _, _, _, err := repo.VocabularyStats(ctx, 10, 0, "", "term", "asc"); err == nil {
			t.Error("VocabularyStats: expected an error")
		}
		if _, err := repo.AllTerms(ctx); err == nil {
			t.Error("AllTerms: expected an error")
		}
		if _, err := repo.EmbeddingsForDocs(ctx, []string{"x"}, domain.EmbeddingProviderHash); err == nil {
			t.Error("EmbeddingsForDocs: expected an error")
		}
		if _, err := repo.SampleEmbeddings(ctx, 10, domain.EmbeddingProviderHash); err == nil {
			t.Error("SampleEmbeddings: expected an error")
		}
		if _, err := repo.DocumentsByIDs(ctx, []string{"x"}); err == nil {
			t.Error("DocumentsByIDs: expected an error")
		}
		if _, err := repo.DocumentsByIDsSortedByCrawledAt(ctx, []string{"x"}); err == nil {
			t.Error("DocumentsByIDsSortedByCrawledAt: expected an error")
		}
		if _, err := repo.DocumentIDsByHost(ctx, []string{"host"}); err == nil {
			t.Error("DocumentIDsByHost: expected an error")
		}
		if _, err := repo.ResolveAliasHosts(ctx, []string{"host"}); err == nil {
			t.Error("ResolveAliasHosts: expected an error")
		}
		if _, err := repo.AllDocumentIDs(ctx); err == nil {
			t.Error("AllDocumentIDs: expected an error")
		}
		if _, err := repo.DocumentIDsAfter(ctx, ""); err == nil {
			t.Error("DocumentIDsAfter: expected an error")
		}
		if err := repo.UpdateEmbedding(ctx, "x", map[string][]float32{domain.EmbeddingProviderHash: {1}}); err == nil {
			t.Error("UpdateEmbedding: expected an error")
		}
		if err := repo.DeleteDocument(ctx, "x"); err == nil {
			t.Error("DeleteDocument: expected an error")
		}
		if err := repo.RecordDocumentAlias(ctx, "https://a", "canon", "merge"); err == nil {
			t.Error("RecordDocumentAlias: expected an error")
		}
		if _, err := repo.AllDocumentFingerprints(ctx); err == nil {
			t.Error("AllDocumentFingerprints: expected an error")
		}
		if err := repo.MergeDocuments(ctx, "canon", []string{"loser"}, "merge"); err == nil {
			t.Error("MergeDocuments: expected an error")
		}
		if _, err := repo.TryAcquireContentDedupLock(ctx); err == nil {
			t.Error("TryAcquireContentDedupLock: expected an error")
		}
		if err := repo.ReleaseContentDedupLock(ctx); err == nil {
			t.Error("ReleaseContentDedupLock: expected an error")
		}
		if _, err := repo.TryAcquirePageRankLock(ctx); err == nil {
			t.Error("TryAcquirePageRankLock: expected an error")
		}
		if err := repo.ReleasePageRankLock(ctx); err == nil {
			t.Error("ReleasePageRankLock: expected an error")
		}
		if _, _, err := repo.ListDocumentAliasGroups(ctx, 10, 0); err == nil {
			t.Error("ListDocumentAliasGroups: expected an error")
		}
		if err := repo.ClearContent(ctx); err == nil {
			t.Error("ClearContent: expected an error")
		}
		if err := repo.ClearSettings(ctx); err == nil {
			t.Error("ClearSettings: expected an error")
		}
		if _, err := repo.HostsIndexed(ctx, []string{"host"}); err == nil {
			t.Error("HostsIndexed: expected an error")
		}
		if _, err := repo.ExistingDocumentIDs(ctx, []string{"x"}); err == nil {
			t.Error("ExistingDocumentIDs: expected an error")
		}
		if _, err := repo.ListDocuments(ctx, 10, ""); err == nil {
			t.Error("ListDocuments: expected an error")
		}
		if _, err := repo.LinkGraph(ctx); err == nil {
			t.Error("LinkGraph: expected an error")
		}
		if err := repo.UpdatePageRanks(ctx, map[string]float64{"x": 1}); err == nil {
			t.Error("UpdatePageRanks: expected an error")
		}
		if _, err := repo.SearchDomains(ctx, "q", 10); err == nil {
			t.Error("SearchDomains: expected an error")
		}
		if _, err := repo.DocumentVersions(ctx, "x"); err == nil {
			t.Error("DocumentVersions: expected an error")
		}
		if _, err := repo.DocumentsOverview(ctx, 5); err == nil {
			t.Error("DocumentsOverview: expected an error")
		}
		if err := repo.SaveSetting(ctx, "k", "v"); err == nil {
			t.Error("SaveSetting: expected an error")
		}
		if _, _, err := repo.GetSetting(ctx, "k"); err == nil {
			t.Error("GetSetting: expected an error")
		}
	})
}
