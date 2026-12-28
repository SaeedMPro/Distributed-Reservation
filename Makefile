SERVICES := flight hotel conference tpm ui

.PHONY: generate vendor build test run scenarios bench up down

generate:            ## regenerate Go code from the .templ files
	go tool templ generate

build: generate
	CGO_ENABLED=0 go build -o bin/ ./cmd/...

test: generate
	go vet ./...
	go test -race ./...

run: build           ## start all five processes without Docker; Ctrl+C stops them
	@trap 'trap - INT TERM EXIT; kill 0' INT TERM EXIT; \
	for s in $(SERVICES); do DEMO_MODE=true ./bin/$$s & done; wait

scenarios: build     ## run the scenarios against real processes
	./bin/scenarios -bin bin

bench: build         ## measure response time and success rate
	./bin/bench -bin bin

vendor:              ## local copy of the modules, so Docker builds offline
	go mod vendor

up: vendor
	docker compose up --build -d --wait

down:
	docker compose down
