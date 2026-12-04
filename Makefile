.PHONY: build test run demo eval docker
build:
	go build -o bin/relayguard ./cmd/relayguard
	go build -o bin/relayguard-eval ./cmd/relayguard-eval
test:
	go vet ./... && go test -race ./...
run:
	go run ./cmd/relayguard -config config/relayguard.json
demo:
	bash scripts/demo.sh
eval:
	go run ./cmd/relayguard-eval -min-pass 0.9
docker:
	docker compose -f deploy/docker-compose.yml up --build
