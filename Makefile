BINARY          := searchengine
PKG_VERSION     := 1.0.0
BUILD_DIR       := build
DEB_DIR         := $(BUILD_DIR)/deb
GPU_CONTROL_DEB_DIR := $(BUILD_DIR)/deb-gpu-control
LOCAL_MCP_AGENT_DEB_DIR := $(BUILD_DIR)/deb-local-mcp-agent
BINARIES        := search admin crawl mcp-web mcp-datetime mcp-sandbox mcp-files mcp-vision mcp-audio mcp-agent mcp-index

.PHONY: all build build-gpu-control build-local-mcp-agent test test-race cover coverage-check lint clean deb deb-gpu-control deb-local-mcp-agent run docker

all: test build

build:
	go build -o $(BUILD_DIR)/$(BINARY)-search ./cmd/search
	go build -o $(BUILD_DIR)/$(BINARY)-admin ./cmd/admin
	go build -o $(BUILD_DIR)/$(BINARY)-crawl ./cmd/crawl
	go build -o $(BUILD_DIR)/$(BINARY)-mcp-web ./cmd/mcp-web
	go build -o $(BUILD_DIR)/$(BINARY)-mcp-datetime ./cmd/mcp-datetime
	go build -o $(BUILD_DIR)/$(BINARY)-mcp-sandbox ./cmd/mcp-sandbox
	go build -o $(BUILD_DIR)/$(BINARY)-mcp-files ./cmd/mcp-files
	go build -o $(BUILD_DIR)/$(BINARY)-mcp-vision ./cmd/mcp-vision
	go build -o $(BUILD_DIR)/$(BINARY)-mcp-audio ./cmd/mcp-audio
	go build -o $(BUILD_DIR)/$(BINARY)-mcp-agent ./cmd/mcp-agent
	go build -o $(BUILD_DIR)/$(BINARY)-mcp-index ./cmd/mcp-index

# gpu-control is built separately from build/deb above -- it's packaged
# into its own .deb (see deb-gpu-control below) since it installs only on
# gpu.mo-sys.de, never alongside search/admin/crawl.
build-gpu-control:
	go build -o $(BUILD_DIR)/$(BINARY)-gpu-control ./cmd/gpu-control

# local-mcp-agent is built separately from build/deb above too -- it's
# packaged into its own .deb (see deb-local-mcp-agent below) since it
# installs on an arbitrary end user's own machine, never alongside
# search/admin/crawl.
build-local-mcp-agent:
	go build -o $(BUILD_DIR)/$(BINARY)-local-mcp-agent ./cmd/local-mcp-agent

run: build
	./$(BUILD_DIR)/$(BINARY)-search

test:
	go test ./...

test-race:
	go test -race ./...

cover:
	go test ./... -coverprofile=$(BUILD_DIR)/coverage.out -covermode=atomic
	go tool cover -func=$(BUILD_DIR)/coverage.out

coverage-check: cover
	@pct=$$(go tool cover -func=$(BUILD_DIR)/coverage.out | tail -1 | grep -oE '[0-9.]+'); \
	echo "Total coverage: $$pct%"; \
	awk -v p=$$pct 'BEGIN { if (p < 100.0) { print "ERROR: coverage below 100%"; exit 1 } }'

lint:
	go vet ./...
	gofmt -l .

clean:
	rm -rf $(BUILD_DIR)

deb: build
	mkdir -p $(DEB_DIR)/DEBIAN
	mkdir -p $(DEB_DIR)/usr/bin
	mkdir -p $(DEB_DIR)/lib/systemd/system
	mkdir -p $(DEB_DIR)/etc/searchengine
	mkdir -p $(DEB_DIR)/var/lib/searchengine
	for bin in $(BINARIES); do \
		cp $(BUILD_DIR)/$(BINARY)-$$bin $(DEB_DIR)/usr/bin/$(BINARY)-$$bin; \
		chmod 755 $(DEB_DIR)/usr/bin/$(BINARY)-$$bin; \
	done
	sed 's/^Version: .*/Version: $(PKG_VERSION)/' packaging/debian/control > $(DEB_DIR)/DEBIAN/control
	cp packaging/debian/postinst $(DEB_DIR)/DEBIAN/postinst
	cp packaging/debian/prerm $(DEB_DIR)/DEBIAN/prerm
	cp packaging/searchengine-search.service $(DEB_DIR)/lib/systemd/system/searchengine-search.service
	cp packaging/searchengine-admin.service $(DEB_DIR)/lib/systemd/system/searchengine-admin.service
	cp packaging/searchengine-crawl.service $(DEB_DIR)/lib/systemd/system/searchengine-crawl.service
	cp packaging/searchengine.env $(DEB_DIR)/etc/searchengine/searchengine.env
	echo "/etc/searchengine/searchengine.env" > $(DEB_DIR)/DEBIAN/conffiles
	chmod 755 $(DEB_DIR)/DEBIAN/postinst $(DEB_DIR)/DEBIAN/prerm
	dpkg-deb --build --root-owner-group $(DEB_DIR) $(BUILD_DIR)/$(BINARY)_$(PKG_VERSION)_amd64.deb
	@echo "Package built: $(BUILD_DIR)/$(BINARY)_$(PKG_VERSION)_amd64.deb"

# Separate .deb, separate install target (gpu.mo-sys.de only) -- see
# packaging/gpu-control/README.md for why this isn't folded into deb above.
deb-gpu-control: build-gpu-control
	mkdir -p $(GPU_CONTROL_DEB_DIR)/DEBIAN
	mkdir -p $(GPU_CONTROL_DEB_DIR)/usr/bin
	mkdir -p $(GPU_CONTROL_DEB_DIR)/lib/systemd/system/vllm-chat.service.d
	mkdir -p $(GPU_CONTROL_DEB_DIR)/etc/searchengine
	cp $(BUILD_DIR)/$(BINARY)-gpu-control $(GPU_CONTROL_DEB_DIR)/usr/bin/searchengine-gpu-control
	chmod 755 $(GPU_CONTROL_DEB_DIR)/usr/bin/searchengine-gpu-control
	sed 's/^Version: .*/Version: $(PKG_VERSION)/' packaging/gpu-control/debian/control > $(GPU_CONTROL_DEB_DIR)/DEBIAN/control
	cp packaging/gpu-control/debian/postinst $(GPU_CONTROL_DEB_DIR)/DEBIAN/postinst
	cp packaging/gpu-control/debian/prerm $(GPU_CONTROL_DEB_DIR)/DEBIAN/prerm
	cp packaging/gpu-control/searchengine-gpu-control.service $(GPU_CONTROL_DEB_DIR)/lib/systemd/system/searchengine-gpu-control.service
	cp packaging/gpu-control/vllm-chat-huihui.service $(GPU_CONTROL_DEB_DIR)/lib/systemd/system/vllm-chat-huihui.service
	cp packaging/gpu-control/vllm-chat-heretic.service $(GPU_CONTROL_DEB_DIR)/lib/systemd/system/vllm-chat-heretic.service
	cp packaging/gpu-control/vllm-chat.service.d/conflicts.conf $(GPU_CONTROL_DEB_DIR)/lib/systemd/system/vllm-chat.service.d/conflicts.conf
	cp packaging/gpu-control/gpu-control.env $(GPU_CONTROL_DEB_DIR)/etc/searchengine/gpu-control.env
	echo "/etc/searchengine/gpu-control.env" > $(GPU_CONTROL_DEB_DIR)/DEBIAN/conffiles
	chmod 755 $(GPU_CONTROL_DEB_DIR)/DEBIAN/postinst $(GPU_CONTROL_DEB_DIR)/DEBIAN/prerm
	dpkg-deb --build --root-owner-group $(GPU_CONTROL_DEB_DIR) $(BUILD_DIR)/searchengine-gpu-control_$(PKG_VERSION)_amd64.deb
	@echo "Package built: $(BUILD_DIR)/searchengine-gpu-control_$(PKG_VERSION)_amd64.deb"

# Separate .deb, separate install target (an arbitrary end user's own
# machine) -- see packaging/local-mcp-agent/README.md for why this isn't
# folded into deb above.
deb-local-mcp-agent: build-local-mcp-agent
	mkdir -p $(LOCAL_MCP_AGENT_DEB_DIR)/DEBIAN
	mkdir -p $(LOCAL_MCP_AGENT_DEB_DIR)/usr/bin
	mkdir -p $(LOCAL_MCP_AGENT_DEB_DIR)/lib/systemd/system
	mkdir -p $(LOCAL_MCP_AGENT_DEB_DIR)/etc/searchengine
	cp $(BUILD_DIR)/$(BINARY)-local-mcp-agent $(LOCAL_MCP_AGENT_DEB_DIR)/usr/bin/searchengine-local-mcp-agent
	chmod 755 $(LOCAL_MCP_AGENT_DEB_DIR)/usr/bin/searchengine-local-mcp-agent
	sed 's/^Version: .*/Version: $(PKG_VERSION)/' packaging/local-mcp-agent/debian/control > $(LOCAL_MCP_AGENT_DEB_DIR)/DEBIAN/control
	cp packaging/local-mcp-agent/debian/postinst $(LOCAL_MCP_AGENT_DEB_DIR)/DEBIAN/postinst
	cp packaging/local-mcp-agent/debian/prerm $(LOCAL_MCP_AGENT_DEB_DIR)/DEBIAN/prerm
	cp packaging/local-mcp-agent/searchengine-local-mcp-agent.service $(LOCAL_MCP_AGENT_DEB_DIR)/lib/systemd/system/searchengine-local-mcp-agent.service
	cp packaging/local-mcp-agent/local-mcp-agent.env $(LOCAL_MCP_AGENT_DEB_DIR)/etc/searchengine/local-mcp-agent.env
	echo "/etc/searchengine/local-mcp-agent.env" > $(LOCAL_MCP_AGENT_DEB_DIR)/DEBIAN/conffiles
	chmod 755 $(LOCAL_MCP_AGENT_DEB_DIR)/DEBIAN/postinst $(LOCAL_MCP_AGENT_DEB_DIR)/DEBIAN/prerm
	dpkg-deb --build --root-owner-group $(LOCAL_MCP_AGENT_DEB_DIR) $(BUILD_DIR)/searchengine-local-mcp-agent_$(PKG_VERSION)_amd64.deb
	@echo "Package built: $(BUILD_DIR)/searchengine-local-mcp-agent_$(PKG_VERSION)_amd64.deb"

docker:
	docker build -t $(BINARY):$(PKG_VERSION) .
