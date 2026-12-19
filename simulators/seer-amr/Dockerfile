# Stage 1: Build static Go binary
FROM golang:1.26-alpine AS builder
WORKDIR /app

COPY go.mod go.sum ./
RUN go mod download

COPY . .
RUN CGO_ENABLED=0 GOOS=linux go build -ldflags="-s -w" -o /virtual-amr ./cmd/virtual-amr

# Stage 2: Minimal runtime image
FROM alpine:3.20
WORKDIR /app

COPY --from=builder /virtual-amr /app/virtual-amr
COPY maps /app/maps

ENV MAPS_DIR=/app/maps \
    INITIAL_MAP=rd0202 \
    INITIAL_STATION=LM1 \
    BIND_ADDR=0.0.0.0 \
    ADMIN_PORT=18080

EXPOSE 19204 19205 19206 19207 19210 18080

ENTRYPOINT ["/app/virtual-amr"]
