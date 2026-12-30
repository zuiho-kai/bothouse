APP        := bothouse
MODULE     := github.com/chenhg5/cc-connect
CMD        := ./cmd/cc-connect
DIST       := dist

# conest: the version is the git tag (release builds get it from the tag via ldflags); no tag = "dev" (no update checks)
VERSION ?= $(shell git describe --tags --match "v*" 2>/dev/null || echo dev)
COMMIT     := $(shell git rev-parse --short HEAD 2>/dev/null || echo "none")
BUILD_TIME := $(shell date -u '+%Y-%m-%dT%H:%M:%SZ')

LDFLAGS := -s -w \
  -X main.version=$(VERSION) \
  -X main.commit=$(COMMIT) \
  -X main.buildTime=$(BUILD_TIME)

# macOS systray requires Cocoa/cgo; other release targets remain pure Go.
release_cgo = $(if $(filter darwin,$(1)),1,0)
release_cc = $(if $(filter darwin,$(1)),clang -arch $(if $(filter amd64,$(2)),x86_64,$(2)),$(CC))
# No -H=windowsgui for windows (#1495): it made the release exe a GUI-subsystem binary, which gets
# no console, so `bothouse --version` and the other subcommands printed nothing from PowerShell.
# Console subsystem (the default) keeps the CLI usable; the tray entry point hides the console
# window Windows allocates for it (cmd/cc-connect/tray_windows.go: hideOwnConsoleWindow).
release_ldflags = $(LDFLAGS)

PLATFORMS := \
  linux/amd64 \
  linux/arm64 \
  darwin/amd64 \
  darwin/arm64 \
  windows/amd64 \
  windows/arm64

# ---------------------------------------------------------------------------
# Selective compilation via build tags.
#
# By default all agents and platforms are included. To build with only
# specific ones, set AGENTS and/or PLATFORMS_INCLUDE:
#
#   make build AGENTS=claudecode PLATFORMS_INCLUDE=feishu,telegram
#
# You can also exclude specific ones:
#
#   make build EXCLUDE=discord,qq,qqbot
# ---------------------------------------------------------------------------

ALL_AGENTS    := acp antigravity claudecode codex copilot cursor devin gemini iflow kimi opencode pi qoder reasonix tmux
ALL_PLATFORMS := feishu telegram discord slack wecom weixin qq qqbot cloud_web twitch
ALL_EXTRAS    := web
ALL_PLATFORMS += youtube

COMMA := ,

# Compute exclusion tags from AGENTS / PLATFORMS_INCLUDE / EXCLUDE variables
_EXCLUDE_TAGS :=

ifdef AGENTS
  _WANTED_AGENTS := $(subst $(COMMA), ,$(AGENTS))
  _EXCLUDE_AGENTS := $(filter-out $(_WANTED_AGENTS),$(ALL_AGENTS))
  _EXCLUDE_TAGS += $(addprefix no_,$(_EXCLUDE_AGENTS))
endif

ifdef PLATFORMS_INCLUDE
  _WANTED_PLATFORMS := $(subst $(COMMA), ,$(PLATFORMS_INCLUDE))
  _EXCLUDE_PLATFORMS := $(filter-out $(_WANTED_PLATFORMS),$(ALL_PLATFORMS))
  _EXCLUDE_TAGS += $(addprefix no_,$(_EXCLUDE_PLATFORMS))
endif

ifdef EXCLUDE
  _EXCLUDE_TAGS += $(addprefix no_,$(subst $(COMMA), ,$(EXCLUDE)))
endif

ifdef NO_WEB
  _EXCLUDE_TAGS += no_web
endif

_BUILD_TAGS := $(strip $(_EXCLUDE_TAGS) goolm)
_TAGS_FLAG  := $(if $(_BUILD_TAGS),-tags '$(_BUILD_TAGS)',)

PNPM ?= pnpm

.PHONY: build build-noweb check-web-build run clean test test-fast test-full test-smoke test-e2e test-release test-release-local test-performance pre-test lint release release-all web hubsrc dshbundle macos-window

web:
	cd web && $(PNPM) install --frozen-lockfile
	cd web && $(PNPM) run build

# The self-hosted platform (role-household hub) bundled for the setup wizard's 「在本机启动」
# (internal/rhhub). HUB_FILES = rh/hub.py and every module it imports, recursively (internal/rhhub/embed_test.go
# TestHubFilesCoverImports checks on every go test).
HUB_SRC   := ../role-household/rh
HUB_DST   := internal/rhhub/src/rh
HUB_FILES := __init__.py hub.py cloudweb.py webpush.py meeting.py brain.py config.py voice.py lock.py errors.py team_exit.py

hubsrc:
	mkdir -p $(HUB_DST)/static
	cp $(addprefix $(HUB_SRC)/,$(HUB_FILES)) $(HUB_DST)/
	cp -R $(HUB_SRC)/static/. $(HUB_DST)/static/

# The DSH plugin the bridge installs (core/dsh_bundle/collab and packages, not in git): copied from
# ../dsh, with the channels UI built when its lib/ does not match its sources (needs node and pnpm).
# A plain `go build` skips this and gives a bridge that says it has no DSH plugin (core/setup_dsh_embed.go).
dshbundle:
	PNPM="$(PNPM)" node ../dsh/scripts/bundle.mjs

check-web-build:
	$(if $(filter no_web,$(_BUILD_TAGS)),$(error Web builds cannot exclude web; use make build-noweb for an API-only binary))

# Standalone macOS WKWebView window helper (keeps the main bridge binary free of WebKit).
macos-window:
	MACOSX_DEPLOYMENT_TARGET=13.0 clang -O2 -fobjc-arc -framework Cocoa -framework WebKit -o BothouseWindow contrib/macos-window/main.m

build: check-web-build web hubsrc dshbundle
	go build $(_TAGS_FLAG) -ldflags "$(LDFLAGS)" -o $(APP) $(CMD)

build-noweb: dshbundle
	go build -tags '$(sort $(_BUILD_TAGS) no_web)' -ldflags "$(LDFLAGS)" -o $(APP)-noweb $(CMD)

run: build
	./$(APP)

clean:
	rm -f $(APP)
	rm -rf $(DIST)

# ---------------------------------------------------------------------------
# Testing targets.
#
# test-fast:  Unit tests + smoke tests (< 2 min). Runs on every push.
# test-full:   Full test suite including regression (< 10 min). PR requirement.
# test-smoke:  Smoke tests only (< 1 min). Quick sanity check.
# test-e2e:    E2E and regression tests only.
# test-release: Full + performance benchmarks. Before release.
# pre-test:    Prerequisites (build + vet) before running tests.
# ---------------------------------------------------------------------------

pre-test:
	go build ./...
	go vet ./...

# Fast test: unit tests + smoke tests
test-fast: pre-test
	go test -parallel=4 -race ./...
	go test -parallel=4 -tags=smoke ./tests/e2e/...

# Full test: unit + smoke + regression (PR requirement)
test-full: pre-test
	go test -parallel=4 -race ./...
	go test -parallel=4 -tags=smoke ./tests/e2e/...
	go test -parallel=2 -tags=regression ./tests/e2e/...

# Smoke tests only
test-smoke: pre-test
	go test -v -tags=smoke ./tests/e2e/...

# E2E/regression tests only
test-e2e: pre-test
	go test -v -tags=regression ./tests/e2e/...

# Performance benchmarks only
test-performance: pre-test
	go test -bench=. -benchmem -tags=performance ./tests/performance/...

# Release test: full + performance benchmarks
test-release: pre-test
	go test -parallel=4 -race ./...
	go test -parallel=4 -tags=smoke ./tests/e2e/...
	go test -parallel=2 -tags=regression ./tests/e2e/...
	go test -bench=. -benchmem -tags=performance ./tests/performance/...

# Release-local gate: deterministic release checks that do not require real IM
# credentials, real provider accounts, or supervisor-managed services.
test-release-local:
	go test ./tests/release_local/...
	go test ./config
	go test ./core -run 'TestEngineSendToSessionWithAttachments|TestProcessInteractiveEvents_SuppressesDuplicateSideChannelText|TestCmdList_AllSessionsVisibleAfterRepeatedNew|TestCmdList_SessionVisibleDuringAgentProcessing|TestEngine_Alias|TestEngine_BannedWords|TestEngine_DisabledCommands'
	go test ./platform/feishu -run 'TestUserIDFromEventFallsBackToUserID|TestResolveUserNameSkipsInvalidLookupID|TestNew_CanDisableInteractiveCards'

# Legacy: runs unit tests only
test:
	go test -v ./...

lint:
	golangci-lint run ./...

release-all: check-web-build web dshbundle clean
	@mkdir -p $(DIST)
	@$(foreach platform,$(PLATFORMS), \
		$(eval GOOS   := $(word 1,$(subst /, ,$(platform)))) \
		$(eval GOARCH := $(word 2,$(subst /, ,$(platform)))) \
		$(eval EXT    := $(if $(filter windows,$(GOOS)),.exe,)) \
		$(eval OUT    := $(DIST)/$(APP)-$(VERSION)-$(GOOS)-$(GOARCH)$(EXT)) \
		echo "Building $(OUT)" && \
		GOOS=$(GOOS) GOARCH=$(GOARCH) CGO_ENABLED=$(call release_cgo,$(GOOS)) CC="$(call release_cc,$(GOOS),$(GOARCH))" \
			go build $(_TAGS_FLAG) -ldflags "$(call release_ldflags,$(GOOS))" -o $(OUT) $(CMD) && \
		if [ "$(GOOS)" = darwin ]; then \
			ARCH_CPU="$(if $(filter amd64,$(GOARCH)),x86_64,$(GOARCH))"; \
			STAGE="$(DIST)/$(APP)-$(VERSION)-$(GOOS)-$(GOARCH)-pkg"; \
			rm -rf "$$STAGE" && mkdir -p "$$STAGE" && \
			cp "$(OUT)" "$$STAGE/$(APP)" && \
			MACOSX_DEPLOYMENT_TARGET=13.0 clang -arch "$$ARCH_CPU" -O2 -fobjc-arc -framework Cocoa -framework WebKit \
				-o "$$STAGE/BothouseWindow" contrib/macos-window/main.m && \
			tar czf "$(OUT).tar.gz" -C "$$STAGE" "$(APP)" "BothouseWindow" && \
			rm -rf "$$STAGE"; \
		fi && \
	) true
	@echo "Packaging archives..."
	@cd $(DIST) && for f in $(APP)-*; do \
		case "$$f" in \
			*.tar.gz|*.zip|*-pkg) continue ;; \
			*.exe) zip "$${f%.exe}.zip" "$$f" ;; \
			*darwin*) continue ;; \
			*)     tar czf "$$f.tar.gz" "$$f" ;; \
		esac; \
	done
	@cd $(DIST) && sha256sum * > checksums.txt
	@echo "Done. Binaries and archives in $(DIST)/"

release: check-web-build dshbundle
	@if [ -z "$(TARGET)" ]; then \
		echo "Usage: make release TARGET=linux/amd64"; \
		echo "Available: $(PLATFORMS)"; \
		exit 1; \
	fi
	@mkdir -p $(DIST)
	$(eval GOOS   := $(word 1,$(subst /, ,$(TARGET))))
	$(eval GOARCH := $(word 2,$(subst /, ,$(TARGET))))
	$(eval EXT    := $(if $(filter windows,$(GOOS)),.exe,))
	$(eval OUT    := $(DIST)/$(APP)-$(VERSION)-$(GOOS)-$(GOARCH)$(EXT))
	GOOS=$(GOOS) GOARCH=$(GOARCH) CGO_ENABLED=$(call release_cgo,$(GOOS)) CC="$(call release_cc,$(GOOS),$(GOARCH))" \
		go build $(_TAGS_FLAG) -ldflags "$(call release_ldflags,$(GOOS))" -o $(OUT) $(CMD)
	@if [ "$(GOOS)" = darwin ]; then \
		ARCH_CPU="$(if $(filter amd64,$(GOARCH)),x86_64,$(GOARCH))"; \
		MACOSX_DEPLOYMENT_TARGET=13.0 clang -arch "$$ARCH_CPU" -O2 -fobjc-arc -framework Cocoa -framework WebKit \
			-o "$(DIST)/BothouseWindow" contrib/macos-window/main.m; \
	fi
	@echo "Built: $(OUT)"
