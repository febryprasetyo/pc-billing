# Image untuk pc-billing-gateway (server Linux 24/7, opsional Wake-on-LAN)
FROM golang:1.24-bookworm AS builder
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
RUN CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build \
    -ldflags="-s -w" \
    -o /out/pc-billing-gateway \
    ./cmd/pc-billing-gateway

FROM gcr.io/distroless/static-debian12
ENV HOME=/data
WORKDIR /data
COPY --from=builder /out/pc-billing-gateway /usr/local/bin/pc-billing-gateway
EXPOSE 8765
ENTRYPOINT ["/usr/local/bin/pc-billing-gateway"]
