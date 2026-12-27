FROM golang:1.26 AS builder

WORKDIR /app

ENV GO111MODULE=on
ENV CGO_ENABLED=0

# Leverage build cache by copying go.mod and go.sum first
COPY go.mod go.sum ./
RUN --mount=type=cache,target=/go/pkg/mod \
    go mod download && go mod verify

# Copy the rest of the source code
COPY . .

RUN --mount=type=cache,target=/go/pkg/mod \
    --mount=type=cache,target=/root/.cache/go-build \
    GOBIN=/out go install -ldflags="-s -w" ./builtin/... && \
    go build -ldflags="-s -w" -o /out/dkron main.go

FROM alpine:3.20
LABEL maintainer="Victor Castell <0x@vcastellm.xyz>"

RUN apk add --no-cache bash ca-certificates docker-cli openssl python3 tzdata

EXPOSE 8080 8946

ENV SHELL=/bin/bash
COPY --from=builder /out/ /usr/local/bin/

ENTRYPOINT ["/usr/local/bin/dkron"]
CMD ["--help"]
