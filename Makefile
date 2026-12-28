GOBIN ?= $(HOME)/.local/bin

.PHONY: install
install:
	GOBIN="$(GOBIN)" go install ./harnesses/pr-loop
