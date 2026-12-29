IMAGE ?= llmp2:latest

.PHONY: build test vet run clean image

build:
	go build -o llmp2 ./cmd/llmp2

test:
	go test ./...

vet:
	go vet ./...

run: build
	LLMP2_DATA_DIR=./data ./llmp2

image:
	docker build -t $(IMAGE) .

clean:
	rm -f llmp2 coverage.out
	rm -rf data
