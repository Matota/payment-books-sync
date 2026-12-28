.PHONY: run test check image

run:
	go run ./cmd/server

test:
	go test -race ./...

check:
	test -z "$$(gofmt -l .)"
	go vet ./...
	terraform -chdir=infra fmt -check

image:
	docker build --build-arg VERSION=$$(git rev-parse --short HEAD) -t payment-books-sync .
