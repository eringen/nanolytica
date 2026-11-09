.PHONY: setup templ assets build singlebinary run test check clean release build-linux build-darwin build-windows prod
VERSION ?= dev
COMMIT ?= $(shell git rev-parse --short HEAD)
LDFLAGS = -s -w -X main.Version=$(VERSION) -X main.Commit=$(COMMIT)
setup:
	npm ci
	go mod download
templ:
	go run github.com/a-h/templ/cmd/templ@v0.3.977 generate
assets:
	npm run build
build: templ assets
	go build -trimpath -ldflags="$(LDFLAGS)" -o nanolytica .
singlebinary: templ assets
	CGO_ENABLED=0 go build -trimpath -tags=embed -ldflags="$(LDFLAGS)" -o nanolytica .
run: build
	./nanolytica
test: templ
	go test ./...
check: templ
	npm run typecheck
	go vet ./...
release: templ assets
	python3 scripts/package-release.py
build-linux: templ assets
	GOOS=linux GOARCH=amd64 python3 scripts/package-release.py
build-darwin: templ assets
	GOOS=darwin GOARCH=arm64 python3 scripts/package-release.py
build-windows: templ assets
	GOOS=windows GOARCH=amd64 python3 scripts/package-release.py
prod: singlebinary
clean:
	rm -f nanolytica
	rm -rf dist
