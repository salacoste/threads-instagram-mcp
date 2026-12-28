# syntax=docker/dockerfile:1

FROM --platform=$BUILDPLATFORM golang:alpine AS builder

WORKDIR /src

ARG TARGETOS=linux
ARG TARGETARCH=amd64
ARG VERSION=v0.0.0-dev
ARG COMMIT=unknown

COPY go.mod go.sum ./
RUN go mod download

COPY . .

RUN CGO_ENABLED=0 GOOS=${TARGETOS} GOARCH=${TARGETARCH} go build \
    -trimpath \
    -ldflags="-s -w -X main.version=${VERSION} -X main.commit=${COMMIT}" \
    -o /out/threads-instagram-mcp \
    ./cmd/threads-instagram-mcp

FROM gcr.io/distroless/static-debian12:nonroot

LABEL org.opencontainers.image.title="threads-instagram-mcp" \
      org.opencontainers.image.description="Local-first MCP server for Meta Threads and Instagram APIs" \
      org.opencontainers.image.source="https://github.com/salacoste/threads-instagram-mcp" \
      org.opencontainers.image.licenses="MIT" \
      io.modelcontextprotocol.server.name="io.github.salacoste/threads-instagram-mcp"

COPY --from=builder /out/threads-instagram-mcp /threads-instagram-mcp

USER nonroot:nonroot

ENTRYPOINT ["/threads-instagram-mcp"]
