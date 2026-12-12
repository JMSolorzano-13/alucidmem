VERSION ?= $(shell git describe --tags --always --dirty 2>/dev/null || echo 0.1.0-dev)
LDFLAGS := -s -w -X github.com/JMSolorzano-13/alucidmem/internal/cli.Version=$(VERSION)
PLATFORMS := darwin/arm64 darwin/amd64 linux/amd64 linux/arm64

.PHONY: build test vet fmt dist pilot clean

build:
	CGO_ENABLED=0 go build -ldflags '$(LDFLAGS)' -o bin/alucidmem ./cmd/alucidmem

test:
	go test ./...

vet:
	go vet ./...
	@test -z "$$(gofmt -l .)" || (gofmt -l . && exit 1)

# Static, CGO-free binaries for every platform (modernc sqlite is pure Go).
dist:
	@mkdir -p dist
	@for p in $(PLATFORMS); do \
	  os=$${p%/*}; arch=$${p#*/}; \
	  echo "build $$os/$$arch"; \
	  CGO_ENABLED=0 GOOS=$$os GOARCH=$$arch go build -ldflags '$(LDFLAGS)' -o dist/alucidmem-$$os-$$arch ./cmd/alucidmem || exit 1; \
	done
	@cd dist && shasum -a 256 alucidmem-* > checksums.txt && cat checksums.txt

pilot: build
	bash scripts/pilot.sh

clean:
	rm -rf bin dist
