# OvenMediaEngine WebRTC Adapter

A Go-based WebRTC adapter for streaming media from FFmpeg to OvenMediaEngine using the OME signaling protocol.

## Prerequisites

- Go 1.21+
- FFmpeg (with H.264 or VP8 encoding) available on command line as "ffmpeg"
- OvenMediaEngine server running with WebRTC provider configured

## Installation

```bash
git clone https://github.com/bchah/ome-webrtc-adapter.git
cd ome-webrtc-adapter
go mod download
go build -o bin/adapter ./cmd/adapter
```

## Quick Start

1. **Create configuration file** (`config.yaml`):

```yaml
ome:
  # WebSocket URL to OvenMediaEngine
  url: "ws://localhost:3333/app/stream"

  # Connection timeout in seconds
  timeout: 10

ffmpeg:
  # Input source - can be file, URL, device, etc.
  input: "/path/to/video.mp4"

  video:
    copy: true
    codec: "libx264"
    bitrate: "2000k"
    width: 1280
    height: 720
    fps: 30
    preset: "veryfast"
    profile: "baseline"

  audio:
    copy: false
    codec: "libopus"
    bitrate: "128k"
    sample_rate: 48000
    channels: 2

  process:
    log_level: "warning"
    buffer_size: "4M"
    thread_queue_size: 512

ice:
  # Gather candidates for this duration (seconds)
  gather_timeout: 5

  filtering:
    host_only: false
    address_types:
      ipv4: true
      ipv6: false
    stun_servers: []
    turn_servers: []

stats:
  detailed: false
```

2. **Run the adapter**:

```bash
./bin/adapter
```

By default, the adapter reads `config.yaml` from your current working directory.
Use `-config` only when you want a different path:

```bash
./bin/adapter -config /path/to/custom-config.yaml
```

3. **Verify streaming** in OvenMediaEngine web console

## Signaling Protocol

The adapter implements OME's WebRTC ingestion signaling protocol:

1. **request_offer**: Adapter requests SDP offer from OME
2. **offer**: OME responds with offer + initial ICE candidates
3. **Adapter processes**: Sets remote description, creates answer
4. **candidate messages**: Adapter sends collected ICE candidates
5. **answer**: Adapter sends SDP answer
6. **Stream established**: Media flows via WebRTC

## Configuration Reference

### OvenMediaEngine Settings
- `url`: WebSocket URL to OME (`ws://host:port/app/stream`)
- `timeout`: Connection timeout (default: 10s)

### FFmpeg Settings
- `input`: Input source (file path, URL, device)
- `video.copy`: pass video through without re-encoding
- `video.codec/bitrate/width/height/fps/preset/profile`: video encoding settings (used when `video.copy: false`)
- `audio.copy`: pass audio through without re-encoding
- `audio.codec/bitrate/sample_rate/channels`: audio encoding settings (used when `audio.copy: false`)
- `process.log_level`: FFmpeg log level (`quiet` to `debug`)
- `process.buffer_size`: FFmpeg buffer size for video encoding path
- `process.thread_queue_size`: FFmpeg input thread queue size

### ICE Settings
- `gather_timeout`: How long to wait for ICE candidates (seconds)
- `filtering.host_only`: Skip non-host candidates
- `filtering.address_types.ipv4/ipv6`: candidate address family filtering
- `filtering.stun_servers`: STUN servers for reflexive candidates
- `filtering.turn_servers`: TURN servers for relay candidates

### Stats Settings
- `detailed`: enable detailed diagnostics logging in signaling/ICE/FFmpeg components

## Docker

Build and run in Docker:

```dockerfile
FROM golang:1.21-alpine AS builder
RUN apk add --no-cache git
WORKDIR /app
COPY . .
RUN go build -o bin/adapter ./cmd/adapter

FROM alpine:latest
RUN apk add --no-cache ffmpeg ca-certificates
COPY --from=builder /app/bin/adapter /usr/local/bin/
COPY config.yaml /etc/ome-adapter/
ENTRYPOINT ["adapter", "-config", "/etc/ome-adapter/config.yaml"]
```

## Development

### Building for Other Platforms
```bash
GOOS=linux GOARCH=amd64 go build -o bin/adapter-linux ./cmd/adapter
GOOS=windows GOARCH=amd64 go build -o bin/adapter.exe ./cmd/adapter
```

## References

- [OvenMediaEngine WebRTC Signaling Protocol](https://docs.ovenmediaengine.com/streaming/webrtc-publishing#signalling-protocol)
- [Pion WebRTC](https://github.com/pion/webrtc)
- [WebRTC RFC 8825](https://datatracker.ietf.org/doc/html/rfc8825)
