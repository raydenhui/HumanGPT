.PHONY: build run serve lint test test-compat test-install go-build go-test

build:
	CGO_ENABLED=0 go build -o bin/humangpt ./cmd/humangpt

run:
	go run ./cmd/humangpt

serve:
	go run ./cmd/humangpt serve

lint:
	test -z "$$(gofmt -l cmd internal)" && go vet ./...

test:
	go vet ./... && go test -race -count=1 ./...

test-compat:
	python -m pytest compat -q

test-install:
	sh -n install.sh && bash scripts/test_install.sh

go-build: build

go-test: test
