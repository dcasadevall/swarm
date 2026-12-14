.PHONY: run test bench lint cover

run:
	go run ./cmd/swarmd

test:
	go test -race ./...

bench:
	go test -run=NONE -bench=. -benchtime=10x ./...

lint:
	gofmt -l .
	go vet ./...

cover:
	go test -coverprofile=coverage.out ./...
	go tool cover -func=coverage.out | tail -1
