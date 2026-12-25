.PHONY: check
check:
	test -z "$$(gofmt -l .)"
	CGO_ENABLED=0 go vet ./...
	# The end-to-end tests build the program themselves, so go would take an old result for a new one.
	CGO_ENABLED=0 go test -count=1 ./...

.PHONY: install
install:
	CGO_ENABLED=0 go install .
