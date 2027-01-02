NAME := example_table
GO := CGO_ENABLED=0 go build -trimpath -ldflags="-s -w"

.PHONY: test darwin linux windows all clean
all: darwin linux windows

test:
	go vet ./... && go test -race ./...

darwin:
	GOOS=darwin GOARCH=amd64 $(GO) -o dist/$(NAME)-x86_64.ext .
	GOOS=darwin GOARCH=arm64 $(GO) -o dist/$(NAME)-arm64.ext .
	lipo -create -output dist/$(NAME).ext dist/$(NAME)-x86_64.ext dist/$(NAME)-arm64.ext

linux:
	GOOS=linux GOARCH=amd64 $(GO) -o dist/$(NAME)-linux-amd64.ext .
	GOOS=linux GOARCH=arm64 $(GO) -o dist/$(NAME)-linux-arm64.ext .

windows:
	GOOS=windows GOARCH=amd64 $(GO) -o dist/$(NAME)-windows-amd64.ext.exe .
	GOOS=windows GOARCH=arm64 $(GO) -o dist/$(NAME)-windows-arm64.ext.exe .

clean:
	rm -rf dist
