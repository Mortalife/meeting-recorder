BINARY := meeting-recorder
BUILD_DIR := build
VERSION := 0.1.0
ORT_VERSION := 1.29.0
WINRES := github.com/tc-hib/go-winres@v0.3.3

LDFLAGS := -s -w -X main.version=$(VERSION)

.PHONY: all build run headless settings test vet fmt icons winres deps gui-deps clean windows

all: build

## build: compile the tray executable for the host platform
build:
	go build -trimpath -ldflags "$(LDFLAGS)" -o $(BUILD_DIR)/$(BINARY) ./cmd/$(BINARY)

## windows: cross-compile for Windows (needs mingw-w64: apt install gcc-mingw-w64-x86-64).
## Fyne's Windows driver uses the OpenGL that ships with the OS, so unlike the
## Linux build this needs no extra headers beyond the mingw toolchain.
## The icon, manifest and version info come from the committed .syso, which the
## Go linker picks up automatically -- no extra flags needed here.
windows:
	GOOS=windows GOARCH=amd64 CGO_ENABLED=1 CC=x86_64-w64-mingw32-gcc \
	go build -trimpath -ldflags "$(LDFLAGS) -H windowsgui" -o $(BUILD_DIR)/$(BINARY).exe ./cmd/$(BINARY)

## run: build and launch the tray app
run: build
	./$(BUILD_DIR)/$(BINARY)

## headless: record from the terminal instead of the tray
headless: build
	./$(BUILD_DIR)/$(BINARY) -headless

## settings: open the settings window on its own, without the tray
settings: build
	./$(BUILD_DIR)/$(BINARY) -settings

## test: run the unit tests
test:
	go test ./...

vet:
	go vet ./...

fmt:
	gofmt -l -w .

## icons: regenerate the tray and application icons from their source drawing
icons:
	go run ./scripts/genicons

## winres: rebuild the Windows resource object (exe icon, manifest, version).
## The result is committed, so an ordinary build never needs this.
winres: icons
	go run $(WINRES) make \
		--in winres/winres.json \
		--out cmd/$(BINARY)/rsrc \
		--arch amd64 \
		--file-version $(VERSION).0 --product-version $(VERSION).0

## deps: download the ONNX Runtime libraries that get embedded into the binary
deps:
	./scripts/fetch-onnxruntime.sh $(ORT_VERSION)

## gui-deps: install the headers Fyne needs to compile the settings window.
## Only needed to BUILD; the shipped binary links these dynamically against
## libraries any desktop already has.
gui-deps:
	sudo apt install -y libgl1-mesa-dev libxcursor-dev libxrandr-dev \
		libxinerama-dev libxi-dev libxxf86vm-dev libwayland-dev libxkbcommon-dev

clean:
	rm -rf $(BUILD_DIR)
