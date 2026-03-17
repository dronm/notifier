APP := notifier
CMD_DIR := ./cmd/notifier
DIST_DIR := dist
BUILD_DIR := $(DIST_DIR)/build
PKG_DIR := $(DIST_DIR)/packages
VERSION ?= $(shell git describe --tags --always --dirty 2>/dev/null || echo dev)
COMMIT ?= $(shell git rev-parse --short HEAD 2>/dev/null || echo none)
BUILD_TIME ?= $(shell date -u +%Y-%m-%dT%H:%M:%SZ)
GO ?= go
GOOS ?= linux
GOARCH ?= amd64
CGO_ENABLED ?= 0
LDFLAGS := -s -w

TARGET := $(BUILD_DIR)/$(APP)
RELEASE_NAME := $(APP)_$(VERSION)_$(GOOS)_$(GOARCH)

.PHONY: all build build-local clean deps fmt vet test run package release print-vars

all: build

build:
	mkdir -p $(BUILD_DIR)
	CGO_ENABLED=$(CGO_ENABLED) GOOS=$(GOOS) GOARCH=$(GOARCH) \
		$(GO) build -trimpath -ldflags "$(LDFLAGS)" -o $(TARGET) $(CMD_DIR)

build-local:
	mkdir -p $(BUILD_DIR)
	$(GO) build -trimpath -ldflags "$(LDFLAGS)" -o $(TARGET) $(CMD_DIR)

deps:
	$(GO) mod tidy
	$(GO) mod download

fmt:
	$(GO) fmt ./...

vet:
	$(GO) vet ./...

test:
	$(GO) test ./...

run:
	$(GO) run $(CMD_DIR)

package: build
	mkdir -p $(PKG_DIR)/$(RELEASE_NAME)
	cp $(TARGET) $(PKG_DIR)/$(RELEASE_NAME)/$(APP)
	[ ! -f .env.example ] || cp .env.example $(PKG_DIR)/$(RELEASE_NAME)/
	[ ! -f README.md ] || cp README.md $(PKG_DIR)/$(RELEASE_NAME)/
	cd $(PKG_DIR) && tar -czf $(RELEASE_NAME).tar.gz $(RELEASE_NAME)

release:
	$(MAKE) clean
	$(MAKE) package GOOS=linux GOARCH=amd64

clean:
	rm -rf $(DIST_DIR)

print-vars:
	@echo APP=$(APP)
	@echo VERSION=$(VERSION)
	@echo COMMIT=$(COMMIT)
	@echo BUILD_TIME=$(BUILD_TIME)
	@echo GOOS=$(GOOS)
	@echo GOARCH=$(GOARCH)
	@echo CGO_ENABLED=$(CGO_ENABLED)
