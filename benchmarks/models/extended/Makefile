SAMPLES ?= 5
ITERATIONS ?= 20
OUT ?= report.json

.PHONY: run test generate
run:
	GOWORK=off go run . -samples $(SAMPLES) -iterations $(ITERATIONS) -out $(OUT)

test:
	GOWORK=off go test ./...

generate:
	./generate.sh
