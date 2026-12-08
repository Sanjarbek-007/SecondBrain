# Build stage: compile a static binary.
FROM golang:1.25-alpine AS build

WORKDIR /src

# Download modules first so this layer is cached when only code changes.
COPY go.mod go.sum ./
RUN go mod download

COPY . .
RUN CGO_ENABLED=0 GOOS=linux go build -trimpath -ldflags="-s -w" -o /out/bot ./cmd/bot

# Run stage: tiny image with CA certificates (needed for HTTPS to Telegram), runs as non-root.
FROM gcr.io/distroless/static-debian12:nonroot

COPY --from=build /out/bot /bot

USER nonroot:nonroot
ENTRYPOINT ["/bot"]
