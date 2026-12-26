# Changelog

## v4.13.146 - 2026-12-26

<!-- Release notes generated using configuration in .github/release.yml at main -->

## What's Changed
### Other Changes
* feat vision generate progress by @M0WA in https://github.com/M0WA/SE/pull/528


**Full Changelog**: https://github.com/M0WA/SE/compare/v4.13.145...v4.13.146


## v4.13.145 - 2026-12-26

<!-- Release notes generated using configuration in .github/release.yml at main -->

## What's Changed
### Other Changes
* fix: forward TMPDIR to stdio MCP server subprocesses by @M0WA in https://github.com/M0WA/SE/pull/526


**Full Changelog**: https://github.com/M0WA/SE/compare/v4.13.144...v4.13.145


## v4.13.144 - 2026-12-25

<!-- Release notes generated using configuration in .github/release.yml at main -->

## What's Changed
### Other Changes
* refactor: remove all legacy schema-migration code from sqlrepo by @M0WA in https://github.com/M0WA/SE/pull/524


**Full Changelog**: https://github.com/M0WA/SE/compare/v4.13.143...v4.13.144


## v4.13.143 - 2026-12-25

<!-- Release notes generated using configuration in .github/release.yml at main -->

## What's Changed
### Other Changes
* remove web toggle by @M0WA in https://github.com/M0WA/SE/pull/522


**Full Changelog**: https://github.com/M0WA/SE/compare/v4.13.142...v4.13.143


## v4.13.142 - 2026-12-25

<!-- Release notes generated using configuration in .github/release.yml at main -->

## What's Changed
### Other Changes
* ci: stop building/uploading .deb packages on every push, release-only by @M0WA in https://github.com/M0WA/SE/pull/519
* feat+fix: reachable MCP tool-name collisions, per-tool sandbox network gating, drop noWebSystemPrompt by @M0WA in https://github.com/M0WA/SE/pull/520


**Full Changelog**: https://github.com/M0WA/SE/compare/v4.13.141...v4.13.142


## v4.13.141 - 2026-12-25

<!-- Release notes generated using configuration in .github/release.yml at main -->

## What's Changed
### Other Changes
* refactor: unify the singleton ChatEndpoint (Default model) into the ChatModel allow-list by @M0WA in https://github.com/M0WA/SE/pull/517


**Full Changelog**: https://github.com/M0WA/SE/compare/v4.13.140...v4.13.141


## v4.13.140 - 2026-12-25

<!-- Release notes generated using configuration in .github/release.yml at main -->

## What's Changed
### Other Changes
* fix: an http-transport MCP tool call was capped at 10s, not its real 5-minute budget by @M0WA in https://github.com/M0WA/SE/pull/515


**Full Changelog**: https://github.com/M0WA/SE/compare/v4.13.139...v4.13.140


## v4.13.139 - 2026-12-25

<!-- Release notes generated using configuration in .github/release.yml at main -->

## What's Changed
### Other Changes
* feat: per-chat, per-tool MCP enable + network-access switches, superseding WebGated/NetworkGated by @M0WA in https://github.com/M0WA/SE/pull/513


**Full Changelog**: https://github.com/M0WA/SE/compare/v4.13.138...v4.13.139


## v4.13.138 - 2026-12-25

<!-- Release notes generated using configuration in .github/release.yml at main -->

## What's Changed
### Other Changes
* fix+refactor: audit batch -- 11 confirmed findings from a project-wide review by @M0WA in https://github.com/M0WA/SE/pull/511


**Full Changelog**: https://github.com/M0WA/SE/compare/v4.13.137...v4.13.138


## v4.13.137 - 2026-12-25

<!-- Release notes generated using configuration in .github/release.yml at main -->

## What's Changed
### Other Changes
* fix: chat sent an MCP server's sealed API key ciphertext as its Bearer token by @M0WA in https://github.com/M0WA/SE/pull/509


**Full Changelog**: https://github.com/M0WA/SE/compare/v4.13.136...v4.13.137


## v4.13.136 - 2026-12-24

<!-- Release notes generated using configuration in .github/release.yml at main -->

## What's Changed
### Other Changes
* feat: best-effort pre-pull mcp-sandbox's Docker images at install time by @M0WA in https://github.com/M0WA/SE/pull/507


**Full Changelog**: https://github.com/M0WA/SE/compare/v4.13.135...v4.13.136


## v4.13.135 - 2026-12-24

<!-- Release notes generated using configuration in .github/release.yml at main -->

## What's Changed
### Other Changes
* fix: mcp-relay 403'd every request -- DNS-rebinding guard rejected the real deployment's own Host header by @M0WA in https://github.com/M0WA/SE/pull/505


**Full Changelog**: https://github.com/M0WA/SE/compare/v4.13.134...v4.13.135


## v4.13.134 - 2026-12-24

<!-- Release notes generated using configuration in .github/release.yml at main -->

## What's Changed
### Other Changes
* fix: a Kind=relay MCP server was unreachable/always-401 on the real deployment by @M0WA in https://github.com/M0WA/SE/pull/503


**Full Changelog**: https://github.com/M0WA/SE/compare/v4.13.133...v4.13.134


## v4.13.133 - 2026-12-24

<!-- Release notes generated using configuration in .github/release.yml at main -->

## What's Changed
### Other Changes
* fix: run-now no longer re-enables a disabled schedule; fix chat scroll-to-top on unfold by @M0WA in https://github.com/M0WA/SE/pull/499


**Full Changelog**: https://github.com/M0WA/SE/compare/v4.13.132...v4.13.133


## v4.13.132 - 2026-12-24

<!-- Release notes generated using configuration in .github/release.yml at main -->

## What's Changed
### Other Changes
* fix: BlockedDomains/AllowedDomains no longer collapse a subdomain to its registrable domain by @M0WA in https://github.com/M0WA/SE/pull/497


**Full Changelog**: https://github.com/M0WA/SE/compare/v4.13.131...v4.13.132


## v4.13.131 - 2026-12-24

<!-- Release notes generated using configuration in .github/release.yml at main -->

## What's Changed
### Other Changes
* sonar backlog and coverage by @M0WA in https://github.com/M0WA/SE/pull/495


**Full Changelog**: https://github.com/M0WA/SE/compare/v4.13.130...v4.13.131


## v4.13.130 - 2026-12-24

<!-- Release notes generated using configuration in .github/release.yml at main -->

## What's Changed
### Other Changes
* feat: 3-tier PrioritizeUnindexed path priority; per-tab Web persistence; rename Default chat model row by @M0WA in https://github.com/M0WA/SE/pull/493


**Full Changelog**: https://github.com/M0WA/SE/compare/v4.13.129...v4.13.130


## v4.13.129 - 2026-12-24

<!-- Release notes generated using configuration in .github/release.yml at main -->

## What's Changed
### Other Changes
* fix: scheduled-crawl completion no longer re-enables a mid-run disable; thinking box no longer resets scroll on each poll by @M0WA in https://github.com/M0WA/SE/pull/490


**Full Changelog**: https://github.com/M0WA/SE/compare/v4.13.128...v4.13.129


## v4.13.128 - 2026-12-24

<!-- Release notes generated using configuration in .github/release.yml at main -->

## What's Changed
### Release Process
* Release v4.13.127 by @github-actions[bot] in https://github.com/M0WA/SE/pull/486
### Other Changes
* ci: fix dropped line-continuation in release.yml's gh release create by @M0WA in https://github.com/M0WA/SE/pull/485
* fix: flaky TestHandleMCPRelay_FullRoundTrip (fixed sleep -> retry) by @M0WA in https://github.com/M0WA/SE/pull/487
* mcp sandbox network gating and thinking default by @M0WA in https://github.com/M0WA/SE/pull/488


**Full Changelog**: https://github.com/M0WA/SE/compare/v4.13.126...v4.13.128


## v4.13.127 - 2026-12-23

<!-- Release notes generated using configuration in .github/release.yml at main -->

## What's Changed
### Other Changes
* ci: fix dropped line-continuation in release.yml's gh release create by @M0WA in https://github.com/M0WA/SE/pull/485


**Full Changelog**: https://github.com/M0WA/SE/compare/v4.13.126...v4.13.127


## v4.13.126 - 2026-12-23

<!-- Release notes generated using configuration in .github/release.yml at main -->

## What's Changed
### Other Changes
* ci: replace softprops/action-gh-release with gh CLI by @M0WA in https://github.com/M0WA/SE/pull/481


**Full Changelog**: https://github.com/M0WA/SE/compare/v4.13.125...v4.13.126


## v4.13.125 - 2026-12-23

<!-- Release notes generated using configuration in .github/release.yml at main -->

## What's Changed
### Other Changes
* Raise test coverage in 9 adapter packages (test-only) by @M0WA in https://github.com/M0WA/SE/pull/478


**Full Changelog**: https://github.com/M0WA/SE/compare/v4.13.124...v4.13.125


## v4.13.124 - 2026-12-23

<!-- Release notes generated using configuration in .github/release.yml at main -->

## What's Changed
### Other Changes
* e2e-check: judge sandbox network checks on the last clean run_python call by @M0WA in https://github.com/M0WA/SE/pull/472


**Full Changelog**: https://github.com/M0WA/SE/compare/v4.13.123...v4.13.124


## v4.13.123 - 2026-12-23

<!-- Release notes generated using configuration in .github/release.yml at main -->

## What's Changed
### Other Changes
* Persist chat token-usage ring, stream progress live, fix stuck scheduled-crawl in_progress by @M0WA in https://github.com/M0WA/SE/pull/474


**Full Changelog**: https://github.com/M0WA/SE/compare/v4.13.122...v4.13.123


## v4.13.122 - 2026-12-22

<!-- Release notes generated using configuration in .github/release.yml at main -->

## What's Changed
### Other Changes
* Stop startup ANN setup from waiting on table locks by @M0WA in https://github.com/M0WA/SE/pull/470


**Full Changelog**: https://github.com/M0WA/SE/compare/v4.13.121...v4.13.122


## v4.13.121 - 2026-12-22

<!-- Release notes generated using configuration in .github/release.yml at main -->

## What's Changed
### Dependencies
* chore(deps): Bump the go-minor-and-patch group across 1 directory with 5 updates by @dependabot[bot] in https://github.com/M0WA/SE/pull/449
* chore(deps): Bump SonarSource/sonarqube-scan-action from 8.5.1 to 9.0.0 by @dependabot[bot] in https://github.com/M0WA/SE/pull/443
### Other Changes
* Drop llama.cpp; fix late system messages and "Prioritize pages not yet indexed" by @M0WA in https://github.com/M0WA/SE/pull/466
* Make mcp-vision Web-aware; add the audio MCP server (transcribe); seed vision and audio rows by @M0WA in https://github.com/M0WA/SE/pull/468


**Full Changelog**: https://github.com/M0WA/SE/compare/v4.13.120...v4.13.121


## v4.13.120 - 2026-12-22

<!-- Release notes generated using configuration in .github/release.yml at main -->

## What's Changed
### Other Changes
* Count tool definitions in the context circle and reserve them from the budget by @M0WA in https://github.com/M0WA/SE/pull/459
* Report a swallowed model failure instead of an empty answer; completion timeout 600 s; vLLM stop timeout by @M0WA in https://github.com/M0WA/SE/pull/463


**Full Changelog**: https://github.com/M0WA/SE/compare/v4.13.119...v4.13.120


## v4.13.119 - 2026-12-22

<!-- Release notes generated using configuration in .github/release.yml at main -->

## What's Changed
### Other Changes
* Send one merged system message to the chat backend (fixes 400/500 on Qwen3.6 with an agent) by @M0WA in https://github.com/M0WA/SE/pull/458


**Full Changelog**: https://github.com/M0WA/SE/compare/v4.13.118...v4.13.119


## v4.13.118 - 2026-12-22

<!-- Release notes generated using configuration in .github/release.yml at main -->

## What's Changed
### Other Changes
* Confine the sandbox network to package installs when the Web toggle is off by @M0WA in https://github.com/M0WA/SE/pull/456


**Full Changelog**: https://github.com/M0WA/SE/compare/v4.13.117...v4.13.118


## v4.13.117 - 2026-12-22

<!-- Release notes generated using configuration in .github/release.yml at main -->

## What's Changed
### Other Changes
* Tell the model not to use the internet when the Web toggle is off by @M0WA in https://github.com/M0WA/SE/pull/452
* Add the vLLM-served Heretic BF16 model as a third seeded chat model by @M0WA in https://github.com/M0WA/SE/pull/453


**Full Changelog**: https://github.com/M0WA/SE/compare/v4.13.116...v4.13.117


## v4.13.116 - 2026-12-21

<!-- Release notes generated using configuration in .github/release.yml at main -->

## What's Changed
### Other Changes
* Keep thinking blocks and tool usage across reloads by @M0WA in https://github.com/M0WA/SE/pull/450


**Full Changelog**: https://github.com/M0WA/SE/compare/v4.13.115...v4.13.116


## v4.13.115 - 2026-12-21

<!-- Release notes generated using configuration in .github/release.yml at main -->

## What's Changed
### Other Changes
* Unicode tokenizer with search-index rebuild, and folded thinking display by @M0WA in https://github.com/M0WA/SE/pull/447


**Full Changelog**: https://github.com/M0WA/SE/compare/v4.13.114...v4.13.115


## v4.13.114 - 2026-12-21

<!-- Release notes generated using configuration in .github/release.yml at main -->

## What's Changed
### Other Changes
* Admin model UI, per-model settings, resumable chat turns, per-chat thinking and sampling by @M0WA in https://github.com/M0WA/SE/pull/445


**Full Changelog**: https://github.com/M0WA/SE/compare/v4.13.113...v4.13.114


## v4.13.113 - 2026-12-21

<!-- Release notes generated using configuration in .github/release.yml at main -->

## What's Changed
### Other Changes
* Admin-chosen active chat model with GPU backend reload, mcp-agent sub-agents, seeded models by @M0WA in https://github.com/M0WA/SE/pull/442


**Full Changelog**: https://github.com/M0WA/SE/compare/v4.13.112...v4.13.113


## v4.13.112 - 2026-12-20

<!-- Release notes generated using configuration in .github/release.yml at main -->

## What's Changed
### Other Changes
* chore(deps): batch all open Dependabot updates by @M0WA in https://github.com/M0WA/SE/pull/437


**Full Changelog**: https://github.com/M0WA/SE/compare/v4.13.111...v4.13.112


## v4.13.111 - 2026-12-20

<!-- Release notes generated using configuration in .github/release.yml at main -->

## What's Changed
### Other Changes
* vision: save a generated video to the account's files even without a chat by @M0WA in https://github.com/M0WA/SE/pull/431


**Full Changelog**: https://github.com/M0WA/SE/compare/v4.13.110...v4.13.111


## v4.13.110 - 2026-12-19

<!-- Release notes generated using configuration in .github/release.yml at main -->

## What's Changed
### Other Changes
* decrypt stored API keys where they were sent sealed (chat endpoint, ComfyUI proxy) by @M0WA in https://github.com/M0WA/SE/pull/429


**Full Changelog**: https://github.com/M0WA/SE/compare/v4.13.109...v4.13.110


## v4.13.109 - 2026-09-28

<!-- Release notes generated using configuration in .github/release.yml at main -->

## What's Changed
### Other Changes
* document-upload: stream a direct image upload straight to the embedding API, never persist it by @M0WA in https://github.com/M0WA/SE/pull/399


**Full Changelog**: https://github.com/M0WA/SE/compare/v4.13.108...v4.13.109


## v4.13.108 - 2026-09-28

<!-- Release notes generated using configuration in .github/release.yml at main -->

## What's Changed
### Other Changes
* vision: fix job-ownership leak, reload-warning bug; remove idle-revert; add configurable upload limits by @M0WA in https://github.com/M0WA/SE/pull/397


**Full Changelog**: https://github.com/M0WA/SE/compare/v4.13.107...v4.13.108


## v4.13.107 - 2026-09-27

<!-- Release notes generated using configuration in .github/release.yml at main -->

## What's Changed
### Other Changes
* vision: remove invented duration/megapixels limits, fix stale-job detection at the source by @M0WA in https://github.com/M0WA/SE/pull/395


**Full Changelog**: https://github.com/M0WA/SE/compare/v4.13.106...v4.13.107


## v4.13.106 - 2026-09-27

<!-- Release notes generated using configuration in .github/release.yml at main -->

## What's Changed
### Other Changes
* vision: expose megapixels/negative prompt/enhance-prompt, fix stale reload-resume state by @M0WA in https://github.com/M0WA/SE/pull/393


**Full Changelog**: https://github.com/M0WA/SE/compare/v4.13.105...v4.13.106


## v4.13.105 - 2026-09-27

<!-- Release notes generated using configuration in .github/release.yml at main -->

## What's Changed
### Other Changes
* vision real aspect ratio duration controls by @M0WA in https://github.com/M0WA/SE/pull/391


**Full Changelog**: https://github.com/M0WA/SE/compare/v4.13.104...v4.13.105


## v4.13.104 - 2026-09-27

<!-- Release notes generated using configuration in .github/release.yml at main -->

## What's Changed
### Other Changes
* vision: any signed-in user can open ComfyUI directly, not admin-only by @M0WA in https://github.com/M0WA/SE/pull/388


**Full Changelog**: https://github.com/M0WA/SE/compare/v4.13.103...v4.13.104


## v4.13.103 - 2026-09-27

<!-- Release notes generated using configuration in .github/release.yml at main -->

## What's Changed
### Other Changes
* gpu-control: fix a real crash decoding a completed generation's history by @M0WA in https://github.com/M0WA/SE/pull/386


**Full Changelog**: https://github.com/M0WA/SE/compare/v4.13.102...v4.13.103


## v4.13.102 - 2026-09-27

<!-- Release notes generated using configuration in .github/release.yml at main -->

## What's Changed
### Other Changes
* vision: implement real text-to-video generation, admin ComfyUI proxy by @M0WA in https://github.com/M0WA/SE/pull/383


**Full Changelog**: https://github.com/M0WA/SE/compare/v4.13.101...v4.13.102


## v4.13.101 - 2026-09-27

<!-- Release notes generated using configuration in .github/release.yml at main -->

## What's Changed
### Other Changes
* gpu-control: authenticate the vLLM readiness poll; sync Chat/Vision toggle to real GPU state by @M0WA in https://github.com/M0WA/SE/pull/381


**Full Changelog**: https://github.com/M0WA/SE/compare/v4.13.100...v4.13.101


## v4.13.100 - 2026-09-27

<!-- Release notes generated using configuration in .github/release.yml at main -->

## What's Changed
### Other Changes
* index.js: fix two SonarCloud findings from the vision-mode work by @M0WA in https://github.com/M0WA/SE/pull/379


**Full Changelog**: https://github.com/M0WA/SE/compare/v4.13.99...v4.13.100


## v4.13.99 - 2026-09-26

<!-- Release notes generated using configuration in .github/release.yml at main -->

## What's Changed
### Other Changes
* vision: add cmd/gpu-control, the GPU-side mode-switching service by @M0WA in https://github.com/M0WA/SE/pull/374


**Full Changelog**: https://github.com/M0WA/SE/compare/v4.13.98...v4.13.99


## v4.13.98 - 2026-09-26

<!-- Release notes generated using configuration in .github/release.yml at main -->

## What's Changed
### Other Changes
* vision: add GPU mode (Vision) settings data model and admin UI by @M0WA in https://github.com/M0WA/SE/pull/372


**Full Changelog**: https://github.com/M0WA/SE/compare/v4.13.97...v4.13.98


## v4.13.97 - 2026-09-26

<!-- Release notes generated using configuration in .github/release.yml at main -->

## What's Changed
### Other Changes
* feat: add optional host firewall hardening for se/gpu.mo-sys.de by @M0WA in https://github.com/M0WA/SE/pull/364


**Full Changelog**: https://github.com/M0WA/SE/compare/v4.13.96...v4.13.97


## v4.13.96 - 2026-09-26

<!-- Release notes generated using configuration in .github/release.yml at main -->

## What's Changed
### Other Changes
* chat: widen leaked-tool-call retry budget; raise completion timeout to 300s by @M0WA in https://github.com/M0WA/SE/pull/362


**Full Changelog**: https://github.com/M0WA/SE/compare/v4.13.95...v4.13.96


## v4.13.95 - 2026-09-25

<!-- Release notes generated using configuration in .github/release.yml at main -->

## What's Changed
### Other Changes
* chat: repair raw control chars so leaked-tool-call detection actually fires by @M0WA in https://github.com/M0WA/SE/pull/360


**Full Changelog**: https://github.com/M0WA/SE/compare/v4.13.94...v4.13.95


## v4.13.94 - 2026-09-25

<!-- Release notes generated using configuration in .github/release.yml at main -->

## What's Changed
### Other Changes
* e2e-check: widen sandbox file-format retry to any attempt failure by @M0WA in https://github.com/M0WA/SE/pull/357


**Full Changelog**: https://github.com/M0WA/SE/compare/v4.13.93...v4.13.94


## v4.13.93 - 2026-09-25

<!-- Release notes generated using configuration in .github/release.yml at main -->

## What's Changed
### Other Changes
* e2e-check: fix flaky sandbox file-format checks (PDF/DOCX/XLSX/TXT) by @M0WA in https://github.com/M0WA/SE/pull/354


**Full Changelog**: https://github.com/M0WA/SE/compare/v4.13.92...v4.13.93


## v4.13.92 - 2026-09-25

<!-- Release notes generated using configuration in .github/release.yml at main -->

## What's Changed
### Other Changes
* docs: fix manual pages stale against current source (incl. admin-is-user) by @M0WA in https://github.com/M0WA/SE/pull/350
* admin: Document upload feature (browser + S3 import, no PageRank) by @M0WA in https://github.com/M0WA/SE/pull/349


**Full Changelog**: https://github.com/M0WA/SE/compare/v4.13.91...v4.13.92


## v4.13.91 - 2026-09-25

<!-- Release notes generated using configuration in .github/release.yml at main -->

## What's Changed
### Other Changes
* docs: finish SE - AI chatbot rebrand, fix dark-mode contrast on docs site by @M0WA in https://github.com/M0WA/SE/pull/346


**Full Changelog**: https://github.com/M0WA/SE/compare/v4.13.90...v4.13.91


## v4.13.90 - 2026-09-24

<!-- Release notes generated using configuration in .github/release.yml at main -->

## What's Changed
### Other Changes
* fix: strip LaTeX math delimiters in chat replies instead of showing raw backslashes by @M0WA in https://github.com/M0WA/SE/pull/338


**Full Changelog**: https://github.com/M0WA/SE/compare/v4.13.89...v4.13.90


## v4.13.89 - 2026-09-24

<!-- Release notes generated using configuration in .github/release.yml at main -->

## What's Changed
### Other Changes
* ci: cache verify-install's apt archives, retry once on failure by @M0WA in https://github.com/M0WA/SE/pull/334
* test: add a curated open-port regression check to e2e-check by @M0WA in https://github.com/M0WA/SE/pull/335


**Full Changelog**: https://github.com/M0WA/SE/compare/v4.13.88...v4.13.89


## v4.13.88 - 2026-09-24

<!-- Release notes generated using configuration in .github/release.yml at main -->

## What's Changed
### Other Changes
* fix: scope chat's message-length cap to user turns, move file strip by @M0WA in https://github.com/M0WA/SE/pull/329


**Full Changelog**: https://github.com/M0WA/SE/compare/v4.13.87...v4.13.88


## v4.13.87 - 2026-09-24

<!-- Release notes generated using configuration in .github/release.yml at main -->

## What's Changed
### Other Changes
* fix: rescue a turn ending on unfinished tool-call narration by @M0WA in https://github.com/M0WA/SE/pull/327


**Full Changelog**: https://github.com/M0WA/SE/compare/v4.13.86...v4.13.87


## v4.13.86 - 2026-09-24

<!-- Release notes generated using configuration in .github/release.yml at main -->

## What's Changed
### Other Changes
* test: broaden e2e-check with standard chatbot QA categories by @M0WA in https://github.com/M0WA/SE/pull/324


**Full Changelog**: https://github.com/M0WA/SE/compare/v4.13.85...v4.13.86


## v4.13.85 - 2026-09-24

<!-- Release notes generated using configuration in .github/release.yml at main -->

## What's Changed
### Dependencies
* chore(deps): Bump docker/metadata-action from 5.9.0 to 6.2.0 by @dependabot[bot] in https://github.com/M0WA/SE/pull/317
* chore(deps): Bump docker/setup-buildx-action from 3.11.1 to 4.4.1 by @dependabot[bot] in https://github.com/M0WA/SE/pull/319
* chore(deps): Bump docker/login-action from 3.6.0 to 4.6.0 by @dependabot[bot] in https://github.com/M0WA/SE/pull/318
### Other Changes
* feat: let vision_similarity/vision_caption accept a pasted image URL by @M0WA in https://github.com/M0WA/SE/pull/322


**Full Changelog**: https://github.com/M0WA/SE/compare/v4.13.84...v4.13.85


## v4.13.84 - 2026-09-24

<!-- Release notes generated using configuration in .github/release.yml at main -->

## What's Changed
### Dependencies
* chore(deps): Bump distroless/static-debian12 from `afa5c87` to `d75cdd7` by @dependabot[bot] in https://github.com/M0WA/SE/pull/316
### Other Changes
* fix: cover every first-party MCP tool in e2e-check, not just some by @M0WA in https://github.com/M0WA/SE/pull/320


**Full Changelog**: https://github.com/M0WA/SE/compare/v4.13.83...v4.13.84


## v4.13.83 - 2026-09-24

<!-- Release notes generated using configuration in .github/release.yml at main -->

## What's Changed
### Other Changes
* fix: bundle recomputeBatch/recomputeOneDocument's shared params by @M0WA in https://github.com/M0WA/SE/pull/314


**Full Changelog**: https://github.com/M0WA/SE/compare/v4.13.82...v4.13.83


## v4.13.82 - 2026-09-24

<!-- Release notes generated using configuration in .github/release.yml at main -->

## What's Changed
### Other Changes
* feat: docker compose installation, published to GHCR on release by @M0WA in https://github.com/M0WA/SE/pull/312


**Full Changelog**: https://github.com/M0WA/SE/compare/v4.13.81...v4.13.82


## v4.13.81 - 2026-09-24

<!-- Release notes generated using configuration in .github/release.yml at main -->

## What's Changed
### Other Changes
* fix: restore the admin nav rail on 6 pages missing it, fix vLLM legend by @M0WA in https://github.com/M0WA/SE/pull/310


**Full Changelog**: https://github.com/M0WA/SE/compare/v4.13.80...v4.13.81


## v4.13.80 - 2026-09-24

<!-- Release notes generated using configuration in .github/release.yml at main -->

## What's Changed
### Other Changes
* test: cover the static-route handlers and several pure utility functions by @M0WA in https://github.com/M0WA/SE/pull/308


**Full Changelog**: https://github.com/M0WA/SE/compare/v4.13.79...v4.13.80


## v4.13.79 - 2026-09-24

<!-- Release notes generated using configuration in .github/release.yml at main -->

## What's Changed
### Other Changes
* perf: use a prepared statement for the embedding upsert hot path by @M0WA in https://github.com/M0WA/SE/pull/306


**Full Changelog**: https://github.com/M0WA/SE/compare/v4.13.78...v4.13.79


## v4.13.78 - 2026-09-23

<!-- Release notes generated using configuration in .github/release.yml at main -->

## What's Changed
### Other Changes
* fix: retry the generic MCP functionality check once before failing by @M0WA in https://github.com/M0WA/SE/pull/304


**Full Changelog**: https://github.com/M0WA/SE/compare/v4.13.77...v4.13.78


## v4.13.77 - 2026-09-23

<!-- Release notes generated using configuration in .github/release.yml at main -->

## What's Changed
### Other Changes
* fix: treat a generic MCP functionality check's "file not found" as a skip by @M0WA in https://github.com/M0WA/SE/pull/302


**Full Changelog**: https://github.com/M0WA/SE/compare/v4.13.76...v4.13.77


## v4.13.76 - 2026-09-23

<!-- Release notes generated using configuration in .github/release.yml at main -->

## What's Changed
### Other Changes
* ci: migrate SonarCloud to CI-based analysis, fix triaged issues by @M0WA in https://github.com/M0WA/SE/pull/300


**Full Changelog**: https://github.com/M0WA/SE/compare/v4.13.75...v4.13.76


## v4.13.75 - 2026-09-23

<!-- Release notes generated using configuration in .github/release.yml at main -->

## What's Changed
### Other Changes
* feat: let chat use an attached image via similarity search and captioning by @M0WA in https://github.com/M0WA/SE/pull/298


**Full Changelog**: https://github.com/M0WA/SE/compare/v4.13.74...v4.13.75


## v4.13.74 - 2026-09-23

<!-- Release notes generated using configuration in .github/release.yml at main -->

## What's Changed
### Other Changes
* feat: checkpoint/resume and live, configurable concurrency for embedding recompute by @M0WA in https://github.com/M0WA/SE/pull/296


**Full Changelog**: https://github.com/M0WA/SE/compare/v4.13.73...v4.13.74


## v4.13.73 - 2026-09-23

<!-- Release notes generated using configuration in .github/release.yml at main -->

## What's Changed
### Other Changes
* fix: don't panic backfilling a pgvector shard for a not-yet-recomputed row by @M0WA in https://github.com/M0WA/SE/pull/294


**Full Changelog**: https://github.com/M0WA/SE/compare/v4.13.72...v4.13.73


## v4.13.72 - 2026-09-23

<!-- Release notes generated using configuration in .github/release.yml at main -->

## What's Changed
### Other Changes
* docs: reflect the self-hosted embedding model swap to Qwen3-VL-Embedding-8B by @M0WA in https://github.com/M0WA/SE/pull/291


**Full Changelog**: https://github.com/M0WA/SE/compare/v4.13.71...v4.13.72


## v4.13.71 - 2026-09-23

<!-- Release notes generated using configuration in .github/release.yml at main -->

## What's Changed
### Other Changes
* feat: e2e-check mcp connectivity checks also verify real functionality by @M0WA in https://github.com/M0WA/SE/pull/286


**Full Changelog**: https://github.com/M0WA/SE/compare/v4.13.70...v4.13.71


## v4.13.70 - 2026-09-23

<!-- Release notes generated using configuration in .github/release.yml at main -->

## What's Changed
### Other Changes
* feat: extend e2e-check with search, agents, mcp, admin/account CRUD, forking by @M0WA in https://github.com/M0WA/SE/pull/284


**Full Changelog**: https://github.com/M0WA/SE/compare/v4.13.69...v4.13.70


## v4.13.69 - 2026-09-23

<!-- Release notes generated using configuration in .github/release.yml at main -->

## What's Changed
### Other Changes
* fix: mcp tool call timeout too short; nginx gateway timeout; add e2e-check by @M0WA in https://github.com/M0WA/SE/pull/282


**Full Changelog**: https://github.com/M0WA/SE/compare/v4.13.68...v4.13.69


## v4.13.68 - 2026-09-23

<!-- Release notes generated using configuration in .github/release.yml at main -->

## What's Changed
### Other Changes
* fix: cap BM25 hit set for semantic rescoring, parallelize per-provider fetch by @M0WA in https://github.com/M0WA/SE/pull/280


**Full Changelog**: https://github.com/M0WA/SE/compare/v4.13.67...v4.13.68


## v4.13.67 - 2026-09-23

<!-- Release notes generated using configuration in .github/release.yml at main -->

## What's Changed
### Other Changes
* Fix catastrophic PageRank LinkGraph query: 26s mean / 91s max -> plain indexed scan by @M0WA in https://github.com/M0WA/SE/pull/278


**Full Changelog**: https://github.com/M0WA/SE/compare/v4.13.66...v4.13.67


## v4.13.66 - 2026-09-23

<!-- Release notes generated using configuration in .github/release.yml at main -->

## What's Changed
### Other Changes
* fix: raise web_search_result_count default; validation-based mcp-web prompt by @M0WA in https://github.com/M0WA/SE/pull/276


**Full Changelog**: https://github.com/M0WA/SE/compare/v4.13.65...v4.13.66


## v4.13.65 - 2026-09-23

<!-- Release notes generated using configuration in .github/release.yml at main -->

## What's Changed
### Other Changes
* docs: trim/correct comments and docs, no behavior change by @M0WA in https://github.com/M0WA/SE/pull/274


**Full Changelog**: https://github.com/M0WA/SE/compare/v4.13.64...v4.13.65


## v4.13.64 - 2026-09-23

<!-- Release notes generated using configuration in .github/release.yml at main -->

## What's Changed
### Other Changes
* fix: uploaded_files.chat_id index crashed migration on a pre-existing table by @M0WA in https://github.com/M0WA/SE/pull/272


**Full Changelog**: https://github.com/M0WA/SE/compare/v4.13.63...v4.13.64


## v4.13.63 - 2026-09-22

<!-- Release notes generated using configuration in .github/release.yml at main -->

## What's Changed
### Other Changes
* Persistent (pinnable) chats, scoped file attachments, MCP call logging by @M0WA in https://github.com/M0WA/SE/pull/270


**Full Changelog**: https://github.com/M0WA/SE/compare/v4.13.62...v4.13.63


## v4.13.62 - 2026-09-22

<!-- Release notes generated using configuration in .github/release.yml at main -->

## What's Changed
### Other Changes
* feat: lowercase local MCP server names; sandbox package installs for run_python/run_go by @M0WA in https://github.com/M0WA/SE/pull/268


**Full Changelog**: https://github.com/M0WA/SE/compare/v4.13.61...v4.13.62


## v4.13.61 - 2026-09-22

<!-- Release notes generated using configuration in .github/release.yml at main -->

## What's Changed
### Other Changes
* chore: fix or dismiss every open SonarCloud issue by @M0WA in https://github.com/M0WA/SE/pull/266


**Full Changelog**: https://github.com/M0WA/SE/compare/v4.13.60...v4.13.61


## v4.13.60 - 2026-09-22

<!-- Release notes generated using configuration in .github/release.yml at main -->

## What's Changed
### Other Changes
* Add docs/index.md as the GitHub Pages landing page by @M0WA in https://github.com/M0WA/SE/pull/260


**Full Changelog**: https://github.com/M0WA/SE/compare/v4.13.59...v4.13.60


## v4.13.59 - 2026-09-22

<!-- Release notes generated using configuration in .github/release.yml at main -->

## What's Changed
### Other Changes
* chat: move attach-file icon into the tab-actions row, fix its color by @M0WA in https://github.com/M0WA/SE/pull/257


**Full Changelog**: https://github.com/M0WA/SE/compare/v4.13.58...v4.13.59


## v4.13.58 - 2026-09-22

<!-- Release notes generated using configuration in .github/release.yml at main -->

## What's Changed
### Other Changes
* dockersandbox: add -host-network as a simpler alternative to -dns/-host-dns by @M0WA in https://github.com/M0WA/SE/pull/255


**Full Changelog**: https://github.com/M0WA/SE/compare/v4.13.57...v4.13.58


## v4.13.57 - 2026-09-22

<!-- Release notes generated using configuration in .github/release.yml at main -->

## What's Changed
### Other Changes
* chat: show uploaded/model-created files as boxes below the transcript by @M0WA in https://github.com/M0WA/SE/pull/253


**Full Changelog**: https://github.com/M0WA/SE/compare/v4.13.56...v4.13.57


## v4.13.56 - 2026-09-22

<!-- Release notes generated using configuration in .github/release.yml at main -->

## What's Changed
### Other Changes
* dockersandbox: add -dns/-host-dns flags for network-enabled sandboxes by @M0WA in https://github.com/M0WA/SE/pull/251


**Full Changelog**: https://github.com/M0WA/SE/compare/v4.13.55...v4.13.56


## v4.13.55 - 2026-09-22

<!-- Release notes generated using configuration in .github/release.yml at main -->

## What's Changed
### Other Changes
* feature file upload download v2 by @M0WA in https://github.com/M0WA/SE/pull/249


**Full Changelog**: https://github.com/M0WA/SE/compare/v4.13.54...v4.13.55


## v4.13.54 - 2026-09-22

<!-- Release notes generated using configuration in .github/release.yml at main -->

## What's Changed
### Other Changes
* mcpclient: raise callTimeout 10s -> 60s; run_go needs real headroom by @M0WA in https://github.com/M0WA/SE/pull/246


**Full Changelog**: https://github.com/M0WA/SE/compare/v4.13.53...v4.13.54


## v4.13.53 - 2026-09-22

<!-- Release notes generated using configuration in .github/release.yml at main -->

## What's Changed
### Other Changes
* Add cmd/mcp-sandbox: MCP server for sandboxed Python/Go execution by @M0WA in https://github.com/M0WA/SE/pull/244


**Full Changelog**: https://github.com/M0WA/SE/compare/v4.13.52...v4.13.53


## v4.13.52 - 2026-09-22

<!-- Release notes generated using configuration in .github/release.yml at main -->

## What's Changed
### Other Changes
* Seed a starter set of global agents on first run by @M0WA in https://github.com/M0WA/SE/pull/242


**Full Changelog**: https://github.com/M0WA/SE/compare/v4.13.51...v4.13.52


## v4.13.51 - 2026-09-22

<!-- Release notes generated using configuration in .github/release.yml at main -->

## What's Changed
### Other Changes
* Tighten header-to-toolbar spacing on the search page by @M0WA in https://github.com/M0WA/SE/pull/240


**Full Changelog**: https://github.com/M0WA/SE/compare/v4.13.50...v4.13.51


## v4.13.50 - 2026-09-22

<!-- Release notes generated using configuration in .github/release.yml at main -->

## What's Changed
### Other Changes
* Add per-user MCP servers (self-service, http-only); fix admin form field widths by @M0WA in https://github.com/M0WA/SE/pull/236


**Full Changelog**: https://github.com/M0WA/SE/compare/v4.13.49...v4.13.50


## v4.13.49 - 2026-09-22

<!-- Release notes generated using configuration in .github/release.yml at main -->

## What's Changed
### Other Changes
* Widen prompt textareas on admin/account pages by @M0WA in https://github.com/M0WA/SE/pull/233


**Full Changelog**: https://github.com/M0WA/SE/compare/v4.13.48...v4.13.49


## v4.13.48 - 2026-09-22

<!-- Release notes generated using configuration in .github/release.yml at main -->

## What's Changed
### Other Changes
* Fix invisible sign-out icon; monochrome logout SVG everywhere by @M0WA in https://github.com/M0WA/SE/pull/231


**Full Changelog**: https://github.com/M0WA/SE/compare/v4.13.47...v4.13.48


## v4.13.47 - 2026-09-22

<!-- Release notes generated using configuration in .github/release.yml at main -->

## What's Changed
### Other Changes
* Wire single-agent addressing into chat; fix header icons/alignment by @M0WA in https://github.com/M0WA/SE/pull/227


**Full Changelog**: https://github.com/M0WA/SE/compare/v4.13.46...v4.13.47


## v4.13.46 - 2026-09-22

<!-- Release notes generated using configuration in .github/release.yml at main -->

## What's Changed
### Other Changes
* Add Agent: a named specialization, admin CRUD (Stage 1) by @M0WA in https://github.com/M0WA/SE/pull/225


**Full Changelog**: https://github.com/M0WA/SE/compare/v4.13.45...v4.13.46


## v4.13.45 - 2026-09-22

<!-- Release notes generated using configuration in .github/release.yml at main -->

## What's Changed
### Other Changes
* Collapse web_fetch/web_search tool result folds by default by @M0WA in https://github.com/M0WA/SE/pull/223


**Full Changelog**: https://github.com/M0WA/SE/compare/v4.13.44...v4.13.45


## v4.13.44 - 2026-09-21

<!-- Release notes generated using configuration in .github/release.yml at main -->

## What's Changed
### Other Changes
* Make mcp-web use the configured web-search result count and fetch user agent by @M0WA in https://github.com/M0WA/SE/pull/220


**Full Changelog**: https://github.com/M0WA/SE/compare/v4.13.43...v4.13.44


## v4.13.43 - 2026-09-21

<!-- Release notes generated using configuration in .github/release.yml at main -->

## What's Changed
### Other Changes
* Remove the %c/strftime prompt-placeholder mechanism by @M0WA in https://github.com/M0WA/SE/pull/216
* Fix 413 from unbounded chat request bodies (chat forking regression) by @M0WA in https://github.com/M0WA/SE/pull/218


**Full Changelog**: https://github.com/M0WA/SE/compare/v4.13.42...v4.13.43


## v4.13.42 - 2026-09-21

<!-- Release notes generated using configuration in .github/release.yml at main -->

## What's Changed
### Other Changes
* Warn web_search tool against trusting snippets unverified by @M0WA in https://github.com/M0WA/SE/pull/215


**Full Changelog**: https://github.com/M0WA/SE/compare/v4.13.41...v4.13.42


## v4.13.41 - 2026-09-21

<!-- Release notes generated using configuration in .github/release.yml at main -->

## What's Changed
### Other Changes
* Add get_datetime MCP server by @M0WA in https://github.com/M0WA/SE/pull/213


**Full Changelog**: https://github.com/M0WA/SE/compare/v4.13.40...v4.13.41


## v4.13.40 - 2026-09-21

<!-- Release notes generated using configuration in .github/release.yml at main -->

## What's Changed
### Other Changes
* Add chat forking and MCP server tool discovery to admin UI by @M0WA in https://github.com/M0WA/SE/pull/211


**Full Changelog**: https://github.com/M0WA/SE/compare/v4.13.39...v4.13.40


## v4.13.39 - 2026-09-21

<!-- Release notes generated using configuration in .github/release.yml at main -->

## What's Changed
### Other Changes
* Trim redundant "use tools when outdated" line from suggested global prompt by @M0WA in https://github.com/M0WA/SE/pull/208


**Full Changelog**: https://github.com/M0WA/SE/compare/v4.13.38...v4.13.39


## v4.13.38 - 2026-09-21

<!-- Release notes generated using configuration in .github/release.yml at main -->

## What's Changed
### Other Changes
* Replace regex-tag chat hooks with native OpenAI-compatible tool-calling by @M0WA in https://github.com/M0WA/SE/pull/206


**Full Changelog**: https://github.com/M0WA/SE/compare/v4.13.37...v4.13.38


## v4.13.37 - 2026-09-21

<!-- Release notes generated using configuration in .github/release.yml at main -->

## What's Changed
### Other Changes
* Always show the chat token-usage donut; center usage % on hover; fix Web-row alignment by @M0WA in https://github.com/M0WA/SE/pull/204


**Full Changelog**: https://github.com/M0WA/SE/compare/v4.13.36...v4.13.37


## v4.13.36 - 2026-09-21

<!-- Release notes generated using configuration in .github/release.yml at main -->

## What's Changed
### Other Changes
* Add admin nav rail to the user-edit subpage by @M0WA in https://github.com/M0WA/SE/pull/202


**Full Changelog**: https://github.com/M0WA/SE/compare/v4.13.35...v4.13.36


## v4.13.35 - 2026-09-21

<!-- Release notes generated using configuration in .github/release.yml at main -->

## What's Changed
### Other Changes
* Fix chat never answering after retries; admin user-edit subpage; select fix by @M0WA in https://github.com/M0WA/SE/pull/200


**Full Changelog**: https://github.com/M0WA/SE/compare/v4.13.34...v4.13.35


## v4.13.34 - 2026-09-21

<!-- Release notes generated using configuration in .github/release.yml at main -->

## What's Changed
### Other Changes
* Add self-service account page: personal chat prompt + password change by @M0WA in https://github.com/M0WA/SE/pull/198


**Full Changelog**: https://github.com/M0WA/SE/compare/v4.13.33...v4.13.34


## v4.13.33 - 2026-09-21

<!-- Release notes generated using configuration in .github/release.yml at main -->

## What's Changed
### Other Changes
* Tell web_search/web_fetch's suggested prompts to retry, capped at 3 tries by @M0WA in https://github.com/M0WA/SE/pull/194


**Full Changelog**: https://github.com/M0WA/SE/compare/v4.13.32...v4.13.33


## v4.13.32 - 2026-09-21

<!-- Release notes generated using configuration in .github/release.yml at main -->

## What's Changed
### Other Changes
* Guard httpembed's outbound calls against cloud-metadata SSRF by @M0WA in https://github.com/M0WA/SE/pull/191


**Full Changelog**: https://github.com/M0WA/SE/compare/v4.13.31...v4.13.32


## v4.13.31 - 2026-09-21

<!-- Release notes generated using configuration in .github/release.yml at main -->

## What's Changed
### Other Changes
* Auto-detect max_context_tokens from the configured chat model by @M0WA in https://github.com/M0WA/SE/pull/189


**Full Changelog**: https://github.com/M0WA/SE/compare/v4.13.30...v4.13.31


## v4.13.30 - 2026-09-21

<!-- Release notes generated using configuration in .github/release.yml at main -->

## What's Changed
### Dependencies
* Bump jsdom from 30.0.1 to 30.1.0 in the npm-minor-and-patch group by @dependabot[bot] in https://github.com/M0WA/SE/pull/186
### Other Changes
* Make the %c prompt placeholder use real strftime, not a Go layout by @M0WA in https://github.com/M0WA/SE/pull/187


**Full Changelog**: https://github.com/M0WA/SE/compare/v4.13.29...v4.13.30


## v4.13.29 - 2026-09-20

<!-- Release notes generated using configuration in .github/release.yml at main -->

## What's Changed
### Other Changes
* Strip hook-call tags from chat answers by @M0WA in https://github.com/M0WA/SE/pull/184


**Full Changelog**: https://github.com/M0WA/SE/compare/v4.13.28...v4.13.29


## v4.13.28 - 2026-09-20

<!-- Release notes generated using configuration in .github/release.yml at main -->

## What's Changed
### Other Changes
* Default to chat mode, compact token badge, two-level hook-result folding by @M0WA in https://github.com/M0WA/SE/pull/181


**Full Changelog**: https://github.com/M0WA/SE/compare/v4.13.27...v4.13.28


## v4.13.27 - 2026-09-20

<!-- Release notes generated using configuration in .github/release.yml at main -->

## What's Changed
### Other Changes
* Stop injecting web-search results in chat; use hooks only by @M0WA in https://github.com/M0WA/SE/pull/177


**Full Changelog**: https://github.com/M0WA/SE/compare/v4.13.26...v4.13.27


## v4.13.26 - 2026-09-20

<!-- Release notes generated using configuration in .github/release.yml at main -->

## What's Changed
### Other Changes
* Tell web_search hook to verify facts via web_fetch, not search excerpts by @M0WA in https://github.com/M0WA/SE/pull/174


**Full Changelog**: https://github.com/M0WA/SE/compare/v4.13.25...v4.13.26


## v4.13.25 - 2026-09-20

<!-- Release notes generated using configuration in .github/release.yml at main -->

## What's Changed
### Other Changes
* Fix the searchengine SearXNG engine: InvalidSchema crash + unreachable host by @M0WA in https://github.com/M0WA/SE/pull/171


**Full Changelog**: https://github.com/M0WA/SE/compare/v4.13.24...v4.13.25


## v4.13.24 - 2026-09-20

<!-- Release notes generated using configuration in .github/release.yml at main -->

## What's Changed
### Other Changes
* Simplify: dedupe truncate/constant-time-header helpers, cut regexp recompilation, fix a garbled doc comment by @M0WA in https://github.com/M0WA/SE/pull/169


**Full Changelog**: https://github.com/M0WA/SE/compare/v4.13.23...v4.13.24


## v4.13.23 - 2026-09-20

<!-- Release notes generated using configuration in .github/release.yml at main -->

## What's Changed
### Other Changes
* Fold RAG into SearXNG as a blended engine instead of a separate toggle by @M0WA in https://github.com/M0WA/SE/pull/167


**Full Changelog**: https://github.com/M0WA/SE/compare/v4.13.22...v4.13.23


## v4.13.22 - 2026-09-20

<!-- Release notes generated using configuration in .github/release.yml at main -->

## What's Changed
### Other Changes
* Add a token-usage donut chart to chat, and a play-icon Send button by @M0WA in https://github.com/M0WA/SE/pull/165


**Full Changelog**: https://github.com/M0WA/SE/compare/v4.13.21...v4.13.22


## v4.13.21 - 2026-09-20

<!-- Release notes generated using configuration in .github/release.yml at main -->

## What's Changed
### Other Changes
* Fix crawl saves failing on pages served in a legacy charset by @M0WA in https://github.com/M0WA/SE/pull/161


**Full Changelog**: https://github.com/M0WA/SE/compare/v4.13.20...v4.13.21


## v4.13.20 - 2026-09-20

<!-- Release notes generated using configuration in .github/release.yml at main -->

## What's Changed
### Other Changes
* Strengthen suggested chat hook prompts against tool-skipping by @M0WA in https://github.com/M0WA/SE/pull/157


**Full Changelog**: https://github.com/M0WA/SE/compare/v4.13.19...v4.13.20


## v4.13.19 - 2026-09-19

<!-- Release notes generated using configuration in .github/release.yml at main -->

## What's Changed
### Other Changes
* Add per-hook static prompts, gate web hooks behind the Web toggle by @M0WA in https://github.com/M0WA/SE/pull/155


**Full Changelog**: https://github.com/M0WA/SE/compare/v4.13.18...v4.13.19


## v4.13.18 - 2026-09-19

<!-- Release notes generated using configuration in .github/release.yml at main -->

## What's Changed
### Other Changes
* Add docs/configuration.md and a CLAUDE.md rule to keep it in sync by @M0WA in https://github.com/M0WA/SE/pull/153


**Full Changelog**: https://github.com/M0WA/SE/compare/v4.13.17...v4.13.18


## v4.13.17 - 2026-09-19

<!-- Release notes generated using configuration in .github/release.yml at main -->

## What's Changed
### Other Changes
* Feed chat hook results back to the model for a real final answer by @M0WA in https://github.com/M0WA/SE/pull/151


**Full Changelog**: https://github.com/M0WA/SE/compare/v4.13.16...v4.13.17


## v4.13.16 - 2026-09-19

<!-- Release notes generated using configuration in .github/release.yml at main -->

## What's Changed
### Other Changes
* Add persistent chat system prompt and regex-triggered script hooks by @M0WA in https://github.com/M0WA/SE/pull/149


**Full Changelog**: https://github.com/M0WA/SE/compare/v4.13.15...v4.13.16


## v4.13.15 - 2026-09-19

<!-- Release notes generated using configuration in .github/release.yml at main -->

## What's Changed
### Other Changes
* Add docs/architecture.md and a CLAUDE.md rule to keep it in sync by @M0WA in https://github.com/M0WA/SE/pull/146


**Full Changelog**: https://github.com/M0WA/SE/compare/v4.13.14...v4.13.15


## v4.13.14 - 2026-09-19

<!-- Release notes generated using configuration in .github/release.yml at main -->

## What's Changed
### Other Changes
* Add admin database clear buttons, move chat toggles, box chat answers by @M0WA in https://github.com/M0WA/SE/pull/144


**Full Changelog**: https://github.com/M0WA/SE/compare/v4.13.13...v4.13.14


## v4.13.13 - 2026-09-19

<!-- Release notes generated using configuration in .github/release.yml at main -->

## What's Changed
### Other Changes
* Enqueue a page's own canonical target, label alias reasons in admin UI by @M0WA in https://github.com/M0WA/SE/pull/142


**Full Changelog**: https://github.com/M0WA/SE/compare/v4.13.12...v4.13.13


## v4.13.12 - 2026-09-19

<!-- Release notes generated using configuration in .github/release.yml at main -->

## What's Changed
### Other Changes
* Fix bool operational settings silently reverting to false on load by @M0WA in https://github.com/M0WA/SE/pull/140


**Full Changelog**: https://github.com/M0WA/SE/compare/v4.13.11...v4.13.12


## v4.13.11 - 2026-09-19

<!-- Release notes generated using configuration in .github/release.yml at main -->

## What's Changed
### Other Changes
* Scroll chat to the start of each new turn, flag trimmed context by @M0WA in https://github.com/M0WA/SE/pull/138


**Full Changelog**: https://github.com/M0WA/SE/compare/v4.13.10...v4.13.11


## v4.13.10 - 2026-09-19

<!-- Release notes generated using configuration in .github/release.yml at main -->

## What's Changed
### Other Changes
* Fix -word search exclusions vetoing unrelated docs sharing a sub-word by @M0WA in https://github.com/M0WA/SE/pull/135


**Full Changelog**: https://github.com/M0WA/SE/compare/v4.13.9...v4.13.10


## v4.13.9 - 2026-09-19

<!-- Release notes generated using configuration in .github/release.yml at main -->

## What's Changed
### Other Changes
* Add a searxng scrape job for se.mo-sys.de's Prometheus agent by @M0WA in https://github.com/M0WA/SE/pull/132


**Full Changelog**: https://github.com/M0WA/SE/compare/v4.13.8...v4.13.9


## v4.13.8 - 2026-09-19

<!-- Release notes generated using configuration in .github/release.yml at main -->

## What's Changed
### Other Changes
* Auto-scroll the chat panel to the newest message by @M0WA in https://github.com/M0WA/SE/pull/129


**Full Changelog**: https://github.com/M0WA/SE/compare/v4.13.7...v4.13.8


## v4.13.7 - 2026-09-19

<!-- Release notes generated using configuration in .github/release.yml at main -->

## What's Changed
### Other Changes
* Enable postgres_exporter's stat_statements collector for query-time metrics by @M0WA in https://github.com/M0WA/SE/pull/122


**Full Changelog**: https://github.com/M0WA/SE/compare/v4.13.6...v4.13.7


## v4.13.6 - 2026-09-19

<!-- Release notes generated using configuration in .github/release.yml at main -->

## What's Changed
### Other Changes
* Fix chat mode not hiding the search UI, add Chat as its own admin nav item by @M0WA in https://github.com/M0WA/SE/pull/119


**Full Changelog**: https://github.com/M0WA/SE/compare/v4.13.5...v4.13.6


## v4.13.5 - 2026-09-19

<!-- Release notes generated using configuration in .github/release.yml at main -->

## What's Changed
### Other Changes
* Fix RunScheduledCrawlNow letting two concurrent crawls of the same schedule run by @M0WA in https://github.com/M0WA/SE/pull/116
* Make prepare-release's duplicate-release guard merge-strategy-agnostic by @M0WA in https://github.com/M0WA/SE/pull/117


**Full Changelog**: https://github.com/M0WA/SE/compare/v4.13.4...v4.13.5


## v4.13.4 - 2026-09-18

<!-- Release notes generated using configuration in .github/release.yml at main -->

## What's Changed
### Other Changes
* Add prometheus-postgres-exporter, reusing searchengine's own DB_DSN by @M0WA in https://github.com/M0WA/SE/pull/112


**Full Changelog**: https://github.com/M0WA/SE/compare/v4.13.3...v4.13.4


## v4.13.3 - 2026-09-18

<!-- Release notes generated using configuration in .github/release.yml at main -->

## What's Changed
### Other Changes
* Stop the Jobs list from reshuffling every time a schedule is toggled by @M0WA in https://github.com/M0WA/SE/pull/110


**Full Changelog**: https://github.com/M0WA/SE/compare/v4.13.2...v4.13.3


## v4.13.2 - 2026-09-18

<!-- Release notes generated using configuration in .github/release.yml at main -->

## What's Changed
### Other Changes
* Group the per-schedule edit page's 23 flat fields into collapsible sections by @M0WA in https://github.com/M0WA/SE/pull/108


**Full Changelog**: https://github.com/M0WA/SE/compare/v4.13.1...v4.13.2


## v4.13.1 - 2026-09-17

<!-- Release notes generated using configuration in .github/release.yml at main -->

## What's Changed
### Other Changes
* Auto-trigger prepare-release.yml on every merge to main by @M0WA in https://github.com/M0WA/SE/pull/106


**Full Changelog**: https://github.com/M0WA/SE/compare/v4.13.0...v4.13.1


## v4.13.0 - 2026-09-17

<!-- Release notes generated using configuration in .github/release.yml at main -->

## What's Changed
### Other Changes
* Replace the flat 10-item admin nav with a grouped sidebar by @M0WA in https://github.com/M0WA/SE/pull/104


**Full Changelog**: https://github.com/M0WA/SE/compare/v4.12.0...v4.13.0


## v4.12.0 - 2026-09-17

<!-- Release notes generated using configuration in .github/release.yml at main -->

## What's Changed
### Other Changes
* Fix crawl speed showing wildly wrong numbers across a process restart by @M0WA in https://github.com/M0WA/SE/pull/101
* Fix vocabulary-refresh full-table scan starving crawl throughput by @M0WA in https://github.com/M0WA/SE/pull/102


**Full Changelog**: https://github.com/M0WA/SE/compare/v4.11.0...v4.12.0


## v4.11.0 - 2026-09-17

<!-- Release notes generated using configuration in .github/release.yml at main -->

## What's Changed
### Other Changes
* Add a postings(doc_id) index -- fixes the real crawl throughput bottleneck by @M0WA in https://github.com/M0WA/SE/pull/99


**Full Changelog**: https://github.com/M0WA/SE/compare/v4.10.0...v4.11.0


## v4.10.0 - 2026-09-17

<!-- Release notes generated using configuration in .github/release.yml at main -->

## What's Changed
### Other Changes
* Shorten long doc comments and reduce complexity repo-wide by @M0WA in https://github.com/M0WA/SE/pull/97


**Full Changelog**: https://github.com/M0WA/SE/compare/v4.9.0...v4.10.0


## v4.9.0 - 2026-09-17

<!-- Release notes generated using configuration in .github/release.yml at main -->

## What's Changed
### Other Changes
* Add a "Clear ended jobs" button and per-job crawl speed to the Jobs page by @M0WA in https://github.com/M0WA/SE/pull/92
* Default the admin debug-search page to 5000 results, paginated by @M0WA in https://github.com/M0WA/SE/pull/93
* Lower the default document-version retention from 5 to 3 by @M0WA in https://github.com/M0WA/SE/pull/94
* Fix crawl-server never actually honoring MaxConcurrentCrawls by @M0WA in https://github.com/M0WA/SE/pull/95


**Full Changelog**: https://github.com/M0WA/SE/compare/v4.8.0...v4.9.0


## v4.8.0 - 2026-09-17

<!-- Release notes generated using configuration in .github/release.yml at main -->

## What's Changed
### Other Changes
* Wait for network idle after the load event, not just load, when rendering by @M0WA in https://github.com/M0WA/SE/pull/88
* Make max concurrent crawls a configurable operational setting by @M0WA in https://github.com/M0WA/SE/pull/90


**Full Changelog**: https://github.com/M0WA/SE/compare/v4.6.0...v4.8.0


## v4.6.0 - 2026-09-17

<!-- Release notes generated using configuration in .github/release.yml at main -->

## What's Changed
### Other Changes
* Add sortable columns to the job detail page table, default newest first by @M0WA in https://github.com/M0WA/SE/pull/86


**Full Changelog**: https://github.com/M0WA/SE/compare/v4.5.0...v4.6.0


## v4.5.0 - 2026-09-17

<!-- Release notes generated using configuration in .github/release.yml at main -->

## What's Changed
### Other Changes
* Add real spacing between sibling form-rows by @M0WA in https://github.com/M0WA/SE/pull/84


**Full Changelog**: https://github.com/M0WA/SE/compare/v4.4.0...v4.5.0


## v4.4.0 - 2026-09-17

<!-- Release notes generated using configuration in .github/release.yml at main -->

## What's Changed
### Other Changes
* Default a new crawl's "prioritize pages not yet indexed" checkbox to on by @M0WA in https://github.com/M0WA/SE/pull/82


**Full Changelog**: https://github.com/M0WA/SE/compare/v4.3.0...v4.4.0


## v4.3.0 - 2026-09-17

<!-- Release notes generated using configuration in .github/release.yml at main -->

## What's Changed
### Other Changes
* Settings page: fix spacing hierarchy, add hover help/defaults, update defaults by @M0WA in https://github.com/M0WA/SE/pull/80


**Full Changelog**: https://github.com/M0WA/SE/compare/v4.2.0...v4.3.0


## v4.2.0 - 2026-09-17

<!-- Release notes generated using configuration in .github/release.yml at main -->

## What's Changed
### Other Changes
* Switch pgvector columns from vector to halfvec, fixing >2000-dim indexing by @M0WA in https://github.com/M0WA/SE/pull/76
* Add per-endpoint configurable chunking for HTTP embedding endpoints by @M0WA in https://github.com/M0WA/SE/pull/77
* Fix pgvector migration race and embedding-chunking correctness bugs by @M0WA in https://github.com/M0WA/SE/pull/78


**Full Changelog**: https://github.com/M0WA/SE/compare/v4.1.0...v4.2.0


## v4.1.0 - 2026-09-17

<!-- Release notes generated using configuration in .github/release.yml at main -->

## What's Changed
### Other Changes
* Add URL canonicalization and content fingerprints (PR1/2: dedup foundation) by @M0WA in https://github.com/M0WA/SE/pull/73
* Add content-dedup batch job, merge, and admin surface (PR2) by @M0WA in https://github.com/M0WA/SE/pull/74


**Full Changelog**: https://github.com/M0WA/SE/compare/v4.0.40...v4.1.0


## v4.0.40 - 2026-09-16

<!-- Release notes generated using configuration in .github/release.yml at main -->

## What's Changed
### Other Changes
* Declare browser-rendering runtime library dependencies for the .deb package by @M0WA in https://github.com/M0WA/SE/pull/70
* Fix multi-row admin forms rendering as a cramped row instead of a stacked list by @M0WA in https://github.com/M0WA/SE/pull/71


**Full Changelog**: https://github.com/M0WA/SE/compare/v4.0.39...v4.0.40


## v4.0.39 - 2026-09-16

<!-- Release notes generated using configuration in .github/release.yml at main -->

## What's Changed
### Other Changes
* Fix embedding endpoint "Test connection" always failing with a blank API key by @M0WA in https://github.com/M0WA/SE/pull/68


**Full Changelog**: https://github.com/M0WA/SE/compare/v4.0.38...v4.0.39


## v4.0.38 - 2026-09-16

<!-- Release notes generated using configuration in .github/release.yml at main -->

## What's Changed
### Other Changes
* Generalize "active for search" to a weighted multi-provider blend by @M0WA in https://github.com/M0WA/SE/pull/66


**Full Changelog**: https://github.com/M0WA/SE/compare/v4.0.37...v4.0.38


## v4.0.37 - 2026-09-16

<!-- Release notes generated using configuration in .github/release.yml at main -->

## What's Changed
### Other Changes
* Tolerate the concurrent-CREATE-TABLE race during migrate() by @M0WA in https://github.com/M0WA/SE/pull/62
* Add external_labels.site to prevent cross-host metric collisions by @M0WA in https://github.com/M0WA/SE/pull/63
* Support any number of configurable HTTP embedding endpoints by @M0WA in https://github.com/M0WA/SE/pull/64


**Full Changelog**: https://github.com/M0WA/SE/compare/v4.0.36...v4.0.37


## v4.0.36 - 2026-09-16

<!-- Release notes generated using configuration in .github/release.yml at main -->

## What's Changed
### Other Changes
* Add real weighted title/body embedding blending by @M0WA in https://github.com/M0WA/SE/pull/56
* Add independent hash/HTTP embedding enable toggles and storage table (Phase 1/4) by @M0WA in https://github.com/M0WA/SE/pull/57
* Store, compute, and search both hash and HTTP embeddings simultaneously (Phase 2+3/4) by @M0WA in https://github.com/M0WA/SE/pull/58
* Add admin UI for independently enabling hash/HTTP embeddings (Phase 4/4) by @M0WA in https://github.com/M0WA/SE/pull/59
* Fix upgrade regression: existing EmbeddingProvider=http would silently revert to hash by @M0WA in https://github.com/M0WA/SE/pull/60


**Full Changelog**: https://github.com/M0WA/SE/compare/v4.0.35...v4.0.36


## v4.0.35 - 2026-09-16

<!-- Release notes generated using configuration in .github/release.yml at main -->

## What's Changed
### Other Changes
* add admin embeddings page by @M0WA in https://github.com/M0WA/SE/pull/54


**Full Changelog**: https://github.com/M0WA/SE/compare/v4.0.34...v4.0.35


## v4.0.34 - 2026-09-16

<!-- Release notes generated using configuration in .github/release.yml at main -->

## What's Changed
### Other Changes
* Make the embedding rate limit cover crawling too, not just recompute by @M0WA in https://github.com/M0WA/SE/pull/52


**Full Changelog**: https://github.com/M0WA/SE/compare/v4.0.33...v4.0.34


## v4.0.33 - 2026-09-15

<!-- Release notes generated using configuration in .github/release.yml at main -->

## What's Changed
### Other Changes
* Respect the embeddings provider's rate limit during recompute by @M0WA in https://github.com/M0WA/SE/pull/49
* Run BM25 and query embedding concurrently; make the recompute rate limit configurable by @M0WA in https://github.com/M0WA/SE/pull/50


**Full Changelog**: https://github.com/M0WA/SE/compare/v4.0.32...v4.0.33


## v4.0.32 - 2026-09-15

<!-- Release notes generated using configuration in .github/release.yml at main -->

## What's Changed
### Other Changes
* Recreate the pgvector column when the embedding dimension changes by @M0WA in https://github.com/M0WA/SE/pull/47


**Full Changelog**: https://github.com/M0WA/SE/compare/v4.0.31...v4.0.32


## v4.0.31 - 2026-09-15

<!-- Release notes generated using configuration in .github/release.yml at main -->

## What's Changed
### Other Changes
* Prefill the embedding model field from the provider's /models endpoint by @M0WA in https://github.com/M0WA/SE/pull/44
* Reset a stale in-progress embedding recompute flag left by a killed process by @M0WA in https://github.com/M0WA/SE/pull/45


**Full Changelog**: https://github.com/M0WA/SE/compare/v4.0.30...v4.0.31


## v4.0.30 - 2026-09-15

<!-- Release notes generated using configuration in .github/release.yml at main -->

## What's Changed
### Other Changes
* Add a background image to the public search page by @M0WA in https://github.com/M0WA/SE/pull/40
* Fix "Search syntax" rendering struck through by the form's divider by @M0WA in https://github.com/M0WA/SE/pull/41
* Add a recompute-embeddings feature so a provider change doesn't need a re-crawl by @M0WA in https://github.com/M0WA/SE/pull/42


**Full Changelog**: https://github.com/M0WA/SE/compare/v4.0.29...v4.0.30


## v4.0.29 - 2026-09-15

<!-- Release notes generated using configuration in .github/release.yml at main -->

## What's Changed
### Other Changes
* Document the release PR's recurring action_required gate by @M0WA in https://github.com/M0WA/SE/pull/27
* Escape crawled text before highlighting search snippets; add CSP/security headers by @M0WA in https://github.com/M0WA/SE/pull/28
* Block SSRF to loopback/private/reserved targets from every fetch path by @M0WA in https://github.com/M0WA/SE/pull/29
* Fix shell-injection via template interpolation in release workflows by @M0WA in https://github.com/M0WA/SE/pull/30
* Redact scheduled-crawl cookie/basic-auth credentials from admin responses by @M0WA in https://github.com/M0WA/SE/pull/31
* Rate-limit POST /login to stop unthrottled password guessing by @M0WA in https://github.com/M0WA/SE/pull/32
* Add an opt-in shared-secret check for crawl-server's internal API by @M0WA in https://github.com/M0WA/SE/pull/33
* Hash session tokens before storing them in the database by @M0WA in https://github.com/M0WA/SE/pull/35
* Redact the embedding API key from error bodies before they're persisted by @M0WA in https://github.com/M0WA/SE/pull/37
* Encrypt the embedding HTTP API key at rest by @M0WA in https://github.com/M0WA/SE/pull/34
* Quote log-injection-prone values written from request input by @M0WA in https://github.com/M0WA/SE/pull/36
* Fix "Run now" silently doing nothing for a schedule stuck in_progress by @M0WA in https://github.com/M0WA/SE/pull/38


**Full Changelog**: https://github.com/M0WA/SE/compare/v4.0.28...v4.0.29


## v4.0.28 - 2026-09-15

<!-- Release notes generated using configuration in .github/release.yml at main -->

## What's Changed
### Other Changes
* Add 8 Overview-page metrics: crawl health, throughput, PageRank spread by @M0WA in https://github.com/M0WA/SE/pull/23
* Fix silent mis-parsing of negated phrases and negated site: filters by @M0WA in https://github.com/M0WA/SE/pull/24
* Add optional support for a real trained embedding model by @M0WA in https://github.com/M0WA/SE/pull/25


**Full Changelog**: https://github.com/M0WA/SE/compare/v4.0.27...v4.0.28


## v4.0.27 - 2026-09-15

<!-- Release notes generated using configuration in .github/release.yml at main -->

## What's Changed
### Other Changes
* tag-release.yml: wait for the merge commit's own CI before tagging by @M0WA in https://github.com/M0WA/SE/pull/20
* Fix the site's type scale, label sizing, and a stray divider by @M0WA in https://github.com/M0WA/SE/pull/21


**Full Changelog**: https://github.com/M0WA/SE/compare/v4.0.26...v4.0.27


## v4.0.26 - 2026-09-15

<!-- Release notes generated using configuration in .github/release.yml at main -->

## What's Changed
### Dependencies
* Bump golang from 1.25-bookworm to 1.27-bookworm by @dependabot[bot] in https://github.com/M0WA/SE/pull/5
* Bump actions/setup-node from 4.4.0 to 7.0.0 by @dependabot[bot] in https://github.com/M0WA/SE/pull/6
* Bump actions/setup-go from 5.6.0 to 7.0.0 by @dependabot[bot] in https://github.com/M0WA/SE/pull/7
* Bump actions/upload-artifact from 4.6.2 to 7.0.1 by @dependabot[bot] in https://github.com/M0WA/SE/pull/8
* Bump actions/download-artifact from 4.3.0 to 8.0.1 by @dependabot[bot] in https://github.com/M0WA/SE/pull/10
* Bump actions/cache from 4.3.0 to 6.1.0 by @dependabot[bot] in https://github.com/M0WA/SE/pull/11
* Bump actions/checkout from 4.4.0 to 7.0.1 by @dependabot[bot] in https://github.com/M0WA/SE/pull/13
* Bump softprops/action-gh-release from 2.6.2 to 3.0.3 by @dependabot[bot] in https://github.com/M0WA/SE/pull/14
* Bump jsdom from 25.0.1 to 30.0.1 by @dependabot[bot] in https://github.com/M0WA/SE/pull/9
* Bump the go-minor-and-patch group with 4 updates by @dependabot[bot] in https://github.com/M0WA/SE/pull/12
### Other Changes
* Add a branch+PR release system, pin workflow actions to commit SHAs by @M0WA in https://github.com/M0WA/SE/pull/2
* Fix CLAUDE.md: the release ruleset no longer requires an approving review by @M0WA in https://github.com/M0WA/SE/pull/3
* Add Dependabot for Go, npm, GitHub Actions, and Docker version updates by @M0WA in https://github.com/M0WA/SE/pull/4
* Bump CI's Go and Node toolchain versions by @M0WA in https://github.com/M0WA/SE/pull/15
* Auto-merge Dependabot PRs once their CI check goes green by @M0WA in https://github.com/M0WA/SE/pull/16
* Redesign the Crawl page to match Settings, rename it to Schedule by @M0WA in https://github.com/M0WA/SE/pull/17
* Fix SQLITE_BUSY on the very first DB ping, not just WAL setup by @M0WA in https://github.com/M0WA/SE/pull/18

## New Contributors
* @M0WA made their first contribution in https://github.com/M0WA/SE/pull/2
* @dependabot[bot] made their first contribution in https://github.com/M0WA/SE/pull/5

**Full Changelog**: https://github.com/M0WA/SE/compare/v4.0.25...v4.0.26

