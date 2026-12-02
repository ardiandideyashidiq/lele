.PHONY: test vet build build-vps

test:
	go test -race -v ./...

vet:
	go vet ./...

build:
	go build -trimpath -ldflags="-s -w" -o dist/lele ./cmd/lele

build-vps:
	GOOS=linux GOARCH=amd64 CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o dist/lele-linux-amd64 ./cmd/lele
