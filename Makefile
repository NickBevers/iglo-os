VERSION ?= $(shell git describe --tags --always --dirty 2>/dev/null || echo dev)
LDFLAGS := -s -w -X main.version=$(VERSION)
# Listed explicitly so Go doesn't scan web/node_modules.
GO_PKGS := ./cmd/... ./internal/... ./dev/... ./web
BUNDLE := dist/iglo-$(VERSION)-linux-amd64
REMOTE_MODULE := github.com/NickBevers/iglo-remote
MUSIC_LIBRARY_DIR ?= $(wildcard ../iglo-music)
MUSIC_LIBRARY_REV := d3c45319c11c6b3584c241bd7685c98f2f6927cc

.PHONY: web build bundle music-library encoder test dev dev-code dev-api dev-web shellcheck deploy demo

web:
	cd web && npm ci && npm run build

build: web
	GOOS=linux GOARCH=amd64 CGO_ENABLED=0 go build -trimpath -ldflags "$(LDFLAGS)" -o $(BUNDLE)/iglo ./cmd/iglo
	GOOS=linux GOARCH=amd64 CGO_ENABLED=0 go build -trimpath -ldflags "$(LDFLAGS)" -o $(BUNDLE)/iglo-agent ./cmd/iglo-agent
	GOOS=linux GOARCH=amd64 CGO_ENABLED=0 go build -trimpath -ldflags "$(LDFLAGS)" -o $(BUNDLE)/stacks/arr/iglo-arr ./cmd/iglo-arr
	GOOS=linux GOARCH=amd64 CGO_ENABLED=0 go build -trimpath -ldflags "$(LDFLAGS)" -o $(BUNDLE)/stacks/jellyfin/iglo-jellyfin ./cmd/iglo-jellyfin
	GOOS=linux GOARCH=amd64 CGO_ENABLED=0 go build -trimpath -ldflags "$(LDFLAGS)" -o $(BUNDLE)/stacks/music/iglo-music ./cmd/iglo-music
	GOOS=linux GOARCH=amd64 CGO_ENABLED=0 go build -trimpath -ldflags "$(LDFLAGS)" -o $(BUNDLE)/stacks/video/iglo-video ./cmd/iglo-video
	GOOS=linux GOARCH=amd64 CGO_ENABLED=0 go build -trimpath -ldflags "$(LDFLAGS)" -o $(BUNDLE)/stacks/inbox/iglo-videotools $(REMOTE_MODULE)/cmd/iglo-videotools

# Package the PC binary and its user unit from the same module release.
encoder:
	@set -eu; \
	version=$$(go list -m -f '{{.Version}}' $(REMOTE_MODULE)); \
	output="dist/iglo-encoder-$$version-linux-amd64"; \
	GOOS=linux GOARCH=amd64 CGO_ENABLED=0 go build -trimpath -ldflags "-s -w -X main.version=$$version" -o "$$output/iglo-encoder" $(REMOTE_MODULE)/cmd/iglo-encoder; \
	module=$$(go list -m -f '{{.Dir}}' $(REMOTE_MODULE)); \
	install -m 0644 "$$module/deploy/encoder/iglo-encoder.service" "$$output/"

# Build the pinned source from a local checkout. Public builds need no private
# Git credentials when they omit the companion checkout.
music-library:
	@set -eu; \
	output="$(abspath $(BUNDLE))/stacks/music"; \
	if [ -z "$(MUSIC_LIBRARY_DIR)" ]; then \
		rm -f "$$output/iglo-music-library" "$$output/iglo-music-library.service"; \
		echo "No iglo-music checkout. Bundling the Music worker only." >&2; \
		exit 0; \
	fi; \
	scratch=$$(mktemp -d); \
	trap 'rm -rf "$$scratch"' EXIT; \
	git -C "$(MUSIC_LIBRARY_DIR)" archive "$(MUSIC_LIBRARY_REV)" -o "$$scratch/source.tar" || { \
		echo "Fetch iglo-music commit $(MUSIC_LIBRARY_REV) into MUSIC_LIBRARY_DIR." >&2; \
		exit 1; \
	}; \
	tar -xf "$$scratch/source.tar" -C "$$scratch"; \
	(cd "$$scratch" && GOOS=linux GOARCH=amd64 CGO_ENABLED=0 go build -trimpath -ldflags "-s -w" -o "$$scratch/iglo-music-library" ./cmd/iglo-music-library); \
	mkdir -p "$$output"; \
	install -m 0755 "$$scratch/iglo-music-library" "$$output/"; \
	install -m 0644 deploy/stacks/music/iglo-music-library.service "$$output/"

bundle: build music-library
	echo "$(VERSION)" >$(BUNDLE)/VERSION
	install -m 0755 deploy/install.sh $(BUNDLE)/install.sh
	install -m 0644 deploy/lib.sh deploy/storage.sh deploy/secrets.sh deploy/scoped-stack.sh deploy/iglo.service deploy/iglo-agent.service deploy/iglo-mdns.service 'deploy/iglo-secrets@.service' deploy/iglo-power.service $(BUNDLE)/
	install -m 0755 deploy/power.sh $(BUNDLE)/power.sh
	install -m 0755 deploy/iglo-mdns $(BUNDLE)/iglo-mdns
	install -m 0755 deploy/stacks/arr/install.sh $(BUNDLE)/stacks/arr/install.sh
	install -m 0644 deploy/stacks/arr/compose.yaml deploy/stacks/arr/recyclarr.yml deploy/stacks/arr/iglo-music-proxy-firewall.service $(BUNDLE)/stacks/arr/
	install -m 0755 deploy/stacks/arr/music-proxy.sh $(BUNDLE)/stacks/arr/
	install -m 0755 deploy/stacks/jellyfin/install.sh $(BUNDLE)/stacks/jellyfin/install.sh
	mkdir -p $(BUNDLE)/stacks/photos
	install -m 0755 deploy/stacks/photos/install.sh deploy/stacks/photos/recovery.sh $(BUNDLE)/stacks/photos/
	install -m 0644 deploy/stacks/photos/compose.yaml deploy/stacks/photos/compose.override.yaml deploy/stacks/photos/compose.gpu.yaml deploy/stacks/photos/backup.sh $(BUNDLE)/stacks/photos/
	install -m 0700 deploy/iglo-photos-key $(BUNDLE)/iglo-photos-key
	mkdir -p $(BUNDLE)/stacks/music $(BUNDLE)/stacks/inbox
	install -m 0755 deploy/stacks/music/install.sh $(BUNDLE)/stacks/music/
	install -m 0644 deploy/stacks/music/iglo-music.service $(BUNDLE)/stacks/music/
	install -m 0755 deploy/stacks/inbox/install.sh $(BUNDLE)/stacks/inbox/
	install -m 0644 deploy/stacks/inbox/iglo-videotools.service deploy/stacks/inbox/iglo-videotools-remote.socket $(BUNDLE)/stacks/inbox/
	install -m 0755 deploy/stacks/video/install.sh deploy/stacks/video/guest.sh $(BUNDLE)/stacks/video/
	install -m 0644 deploy/stacks/video/iglo-video.service $(BUNDLE)/stacks/video/
	mkdir -p $(BUNDLE)/stacks/fdroid
	install -m 0755 deploy/stacks/fdroid/install.sh $(BUNDLE)/stacks/fdroid/
	install -m 0644 deploy/stacks/fdroid/repository.py deploy/stacks/fdroid/com.nickbevers.iglomusic.yml deploy/stacks/fdroid/nginx.conf deploy/stacks/fdroid/iglo-fdroid.service deploy/stacks/fdroid/iglo-fdroid-import.service deploy/stacks/fdroid/iglo-fdroid-import.timer $(BUNDLE)/stacks/fdroid/
	mkdir -p $(BUNDLE)/stacks/gaming
	install -m 0755 deploy/stacks/gaming/install.sh deploy/stacks/gaming/diagnose.sh $(BUNDLE)/stacks/gaming/
	install -m 0644 deploy/stacks/gaming/compose.yaml deploy/stacks/gaming/config.toml $(BUNDLE)/stacks/gaming/
	mkdir -p $(BUNDLE)/stacks/headscale
	install -m 0755 deploy/stacks/headscale/install.sh deploy/stacks/headscale/guest.sh $(BUNDLE)/stacks/headscale/
	install -m 0644 deploy/stacks/headscale/validate.py deploy/stacks/headscale/config.yaml.in deploy/stacks/headscale/Caddyfile.in deploy/stacks/headscale/headscale.service deploy/stacks/headscale/caddy.service deploy/stacks/headscale/nftables.conf $(BUNDLE)/stacks/headscale/
	# COPYFILE_DISABLE stops macOS tar from adding ._ files, which the agent refuses.
	COPYFILE_DISABLE=1 tar -czf $(BUNDLE).tar.gz -C dist $(notdir $(BUNDLE))

# deploy checks, builds, signs and installs the tagged commit on your host:
# make deploy HOST=root@pve. See docs/development.md.
deploy:
	MUSIC_LIBRARY_DIR="$(MUSIC_LIBRARY_DIR)" NO_MUSIC_LIBRARY="$(NO_MUSIC_LIBRARY)" deploy/deploy.sh "$(HOST)"

# demo builds the fake-data demo on this machine and uploads only the result,
# so Vercel never builds anything. Run it from a clean main, from the repo root.
# See docs/development.md.
demo:
	@test "$$(git rev-parse --abbrev-ref HEAD)" = main || { echo "Deploy the demo from main." >&2; exit 1; }
	@test -z "$$(git status --porcelain)" || { echo "Commit or stash your changes first." >&2; exit 1; }
	vercel pull --yes --environment=production
	vercel build --prod
	vercel deploy --prebuilt --prod

# Every shell script, also the ones without .sh, checked with the sourced
# files they name. Pinned, so CI and a laptop find the same things.
SHELL_SCRIPTS := $(sort $(shell git ls-files '*.sh') deploy/stacks/arr/music-proxy.sh) deploy/iglo-mdns deploy/iglo-photos-key dev/bin/tailscale
shellcheck:
	docker run --rm -v "$(CURDIR):/mnt" -w /mnt koalaman/shellcheck:v0.10.0 -x -S warning $(SHELL_SCRIPTS)

test:
	go vet $(GO_PKGS)
	go test $(GO_PKGS)
	python3 -B -m unittest discover -s deploy/stacks/fdroid
	cd web && npm test && npm run lint && npm run typecheck

# Everything on this computer, with a fake Proxmox and host agent. Open http://localhost:5173.
dev:
	./dev/run.sh

# The login code for the dev admin.
dev-code:
	@go run ./dev/mock code

# Against a real Proxmox. Needs PROXMOX_URL, PROXMOX_TOKEN_ID and PROXMOX_TOKEN_SECRET, and an admin
# created with: IGLO_DATA_DIR=.data go run ./cmd/iglo admin
dev-api:
	IGLO_DEV=1 IGLO_HTTP_ADDR=127.0.0.1:8080 IGLO_DATA_DIR=.data go run ./cmd/iglo serve

dev-web:
	cd web && npm run dev
