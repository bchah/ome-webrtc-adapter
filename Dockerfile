FROM golang:1.21-alpine AS builder
RUN apk add --no-cache git
WORKDIR /app
COPY . .
RUN go build -o bin/adapter ./cmd/adapter

FROM alpine:latest
RUN apk add --no-cache ffmpeg ca-certificates
COPY --from=builder /app/bin/adapter /usr/local/bin/
COPY config.yaml /etc/ome-adapter/
COPY teststream.mp4 /teststream.mp4
ENTRYPOINT ["adapter", "-config", "/etc/ome-adapter/config.yaml"]