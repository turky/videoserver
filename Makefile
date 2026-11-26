# make        : Web 画面をビルドしてから bin/videoserver を作る
# make go     : Go だけビルド（web/dist にある画面をそのまま埋め込む）
# make dev    : Vite の開発サーバー（http://localhost:5173、API は :8080 の serve に転送）
NPM := COREPACK_ENABLE_DOWNLOAD_PROMPT=0 corepack npm

.PHONY: all web go test dev clean

all: web go

web/node_modules: web/package-lock.json
	cd web && $(NPM) ci
	touch $@

web: web/node_modules
	cd web && $(NPM) run build
	touch web/dist/.gitkeep

go:
	go build -o bin/videoserver ./cmd/videoserver

test:
	go vet ./...
	go test ./...
	cd web && $(NPM) run typecheck

dev: web/node_modules
	cd web && $(NPM) run dev

clean:
	rm -rf bin web/dist/assets web/dist/index.html
