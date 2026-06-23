GO ?= go
BIN := uuugo

.PHONY: all build test race vet fmt clean hwtest

all: build

build:
	$(GO) build -o $(BIN) ./cmd/uuugo

test:
	$(GO) test ./...

race:
	$(GO) test -race ./...

vet:
	$(GO) vet ./...

fmt:
	$(GO) fmt ./...

# Real-USB test against an attached i.MX/fastboot device (skips if none).
hwtest:
	$(GO) test -tags hwtest -run TestRealDeviceOpen ./internal/usb -v

clean:
	rm -f $(BIN)
