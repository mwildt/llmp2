.PHONY: build test vet run clean

build:
	go build -o llmp2 ./cmd/llmp2

test:
	go test ./...

vet:
	go vet ./...

run: build
	LLMP2_DATA_DIR=./data ./llmp2

clean:
	rm -f llmp2 coverage.out
	rm -rf data
