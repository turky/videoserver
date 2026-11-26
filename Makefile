# make        : Web 画面をビルドしてから bin/videoserver を作る
# make go     : Go だけビルド（web/dist にある画面をそのまま埋め込む）
# make service: systemd のユニットを bin/videoserver.service に作る（導入方法はファイル先頭）
# make dev    : Vite の開発サーバー（http://localhost:5173、API は :8080 の serve に転送）
NPM := COREPACK_ENABLE_DOWNLOAD_PROMPT=0 corepack npm

.PHONY: all web go test dev clean service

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

service:
	mkdir -p bin
	sed -e 's|@DIR@|$(CURDIR)|g' -e 's|@USER@|$(shell id -un)|g' deploy/videoserver.service.in > bin/videoserver.service
	@echo "bin/videoserver.service を作りました。導入:"
	@echo "  sudo cp bin/videoserver.service /etc/systemd/system/ && sudo systemctl daemon-reload && sudo systemctl enable --now videoserver"

dev: web/node_modules
	cd web && $(NPM) run dev

clean:
	rm -rf bin web/dist/assets web/dist/index.html
