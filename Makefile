.PHONY: run send test check image

run:
	docker compose up --build

send:
	go run ./cmd/sendevent $(ARGS)

# Uses the database and queue from docker compose.
test:
	docker compose up --wait postgres queue
	REQUIRE_SERVICES=1 go test -race ./...

check:
	test -z "$$(gofmt -l .)"
	go vet ./...
	terraform -chdir=infra fmt -check

image:
	docker build --build-arg VERSION=$$(git rev-parse --short HEAD) -t payment-books-sync .
