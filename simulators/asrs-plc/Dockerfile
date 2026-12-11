FROM golang:1.26-alpine AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
RUN CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /out/plcsim ./cmd/plcsim

FROM gcr.io/distroless/static-debian12:nonroot
WORKDIR /app
COPY --from=build /out/plcsim /app/plcsim
COPY --from=build /src/config /app/config
USER nonroot:nonroot
EXPOSE 1102 8090
ENTRYPOINT ["/app/plcsim", "-config", "/app/config", "-s7-addr", ":1102", "-web-addr", ":8090"]
