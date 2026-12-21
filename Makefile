# Goga — verify is the one gate: fitness scripts + vet + full test suite.
.PHONY: verify test vet
verify: vet
	./scripts/arch-check.sh
	./scripts/contract-check.sh
	./scripts/data-check.sh
	go test ./...
vet:
	go vet ./...
test:
	go test ./...
