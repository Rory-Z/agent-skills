GOBIN ?= $(HOME)/.local/bin

.PHONY: install
install:
	GOBIN="$(GOBIN)" go install -trimpath -buildvcs=false ./harnesses/pr-loop
