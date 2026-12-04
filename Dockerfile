FROM golang:1.27.4-alpine AS builder

ARG VERSION=dev
ARG COMMIT=unknown
ARG BUILD_TIME=unknown

WORKDIR /src
RUN apk add --no-cache ca-certificates
COPY go.mod go.sum ./
RUN go mod download
COPY . .
RUN CGO_ENABLED=0 GOOS=linux go build -trimpath \
    -ldflags "-s -w -X github.com/aliwert/relay-forge/internal/build.Version=${VERSION} -X github.com/aliwert/relay-forge/internal/build.Commit=${COMMIT} -X github.com/aliwert/relay-forge/internal/build.BuildTime=${BUILD_TIME}" \
    -o /out/relayforge ./cmd/relayforge

FROM alpine:3.21

RUN apk add --no-cache ca-certificates \
    && addgroup -g 65532 -S relayforge \
    && adduser -u 65532 -S -G relayforge relayforge

COPY --from=builder --chown=65532:65532 /out/relayforge /usr/local/bin/relayforge

USER 65532:65532
WORKDIR /app
EXPOSE 8080 8081
ENTRYPOINT ["/usr/local/bin/relayforge"]
CMD ["api"]
