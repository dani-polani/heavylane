.PHONY: check
check:
	test -z "$$(gofmt -l .)"
	CGO_ENABLED=0 go vet ./...
	CGO_ENABLED=0 go test ./...

.PHONY: install
install:
	CGO_ENABLED=0 go install .
