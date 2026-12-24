.PHONY: build web go test run clean

build: web go

web:
	cd web && npm install --no-audit --no-fund && npm run build

go:
	go build -o slipterm ./cmd/slipterm

test:
	go test -timeout 60s ./...
	go vet ./...

run: build
	./slipterm

clean:
	rm -f slipterm
	rm -rf web/dist
