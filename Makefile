# Makefile for Sagittarius A* (aig)
#
# Works with GNU make on Linux/macOS (sh) and on Windows (cmd.exe, e.g. make
# from scoop/choco/winget without a Unix shell on PATH). Recipes avoid
# shell-specific syntax: `go build -o` creates the output directory itself,
# and cross-compile targets pass GOOS/GOARCH as exported make variables.

BINARY     := aig
MODULE     := github.com/clitorhea/sagittarius-astar.git
CMD        := ./cmd/aig
BIN_DIR    := bin

ifeq ($(OS),Windows_NT)
  # Pin cmd.exe: make would otherwise pick up an sh.exe on PATH (Git Bash),
  # and the commands below are written for cmd.
  SHELL    := cmd.exe
  EXE      := .exe
  NULLDEV  := NUL
  RMDIR    := if exist $(BIN_DIR) rmdir /s /q $(BIN_DIR)
  RUNBIN   := $(BIN_DIR)\$(BINARY)$(EXE)
  HELP     := findstr /b /c:"\#\# " Makefile
else
  EXE      :=
  NULLDEV  := /dev/null
  RMDIR    := rm -rf $(BIN_DIR)
  RUNBIN   := ./$(BIN_DIR)/$(BINARY)
  HELP     := grep -E '^\#\# ' Makefile | sed 's/\#\# /  /'
endif

VERSION    ?= $(shell git describe --tags --always --dirty 2>$(NULLDEV) || echo dev)
LDFLAGS    := -ldflags="-s -w -X main.version=$(VERSION)"

# The race detector needs cgo (a C compiler); skip it where cgo is off,
# which is the default on Windows without gcc.
RACE       := $(if $(filter 1,$(shell go env CGO_ENABLED)),-race,)

.PHONY: all build build-linux build-windows build-all clean test vet fmt tidy run eval help

all: build

## build: compile for the current host OS/arch
build:
	go build $(LDFLAGS) -o $(BIN_DIR)/$(BINARY)$(EXE) $(CMD)
	@echo Built $(BIN_DIR)/$(BINARY)$(EXE)

## build-linux: cross-compile for Linux (amd64)
build-linux: export GOOS := linux
build-linux: export GOARCH := amd64
build-linux:
	go build $(LDFLAGS) -o $(BIN_DIR)/$(BINARY)-linux-amd64 $(CMD)
	@echo Built $(BIN_DIR)/$(BINARY)-linux-amd64

## build-windows: cross-compile for Windows (amd64)
build-windows: export GOOS := windows
build-windows: export GOARCH := amd64
build-windows:
	go build $(LDFLAGS) -o $(BIN_DIR)/$(BINARY)-windows-amd64.exe $(CMD)
	@echo Built $(BIN_DIR)/$(BINARY)-windows-amd64.exe

## build-all: cross-compile for all supported targets
build-all: build-linux build-windows

## run: build and run the agent (uses GEMINI_API_KEY by default)
run: build
	$(RUNBIN)

## test: run all unit tests (with -race when cgo is available)
test:
	go test -v $(RACE) ./...

## eval: run the small-context eval with your aig config (costs tokens; WINDOWS=8192,16384 RUNS=2 MODES=solo,lead EVAL_ARGS="-tasks rename-find")
WINDOWS   ?= 8192,16384,32768
RUNS      ?= 1
MODES     ?= solo
EVAL_ARGS ?=
eval:
	go run ./cmd/aig-eval -windows $(WINDOWS) -runs $(RUNS) -modes $(MODES) $(EVAL_ARGS)

## vet: run go vet
vet:
	go vet ./...

## fmt: format all Go source files
fmt:
	gofmt -w .

## tidy: update go.sum and remove unused dependencies
tidy:
	go mod tidy

## clean: remove compiled binaries
clean:
	$(RMDIR)
	@echo Cleaned

## help: display this help message
help:
	$(info Sagittarius A* (aig) - Makefile targets:)
	@$(HELP)
