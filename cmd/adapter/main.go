package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"io/ioutil"
	"log"
	"net"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"

	"github.com/pion/rtp"
	"github.com/pion/webrtc/v3"
	"github.com/streamwell/ome-webrtc-adapter/internal/config"
	"github.com/streamwell/ome-webrtc-adapter/internal/ice"
	"github.com/streamwell/ome-webrtc-adapter/internal/media"
	"github.com/streamwell/ome-webrtc-adapter/internal/signaling"
)

func main() {
	configFile := flag.String("config", "", "Path to configuration file (optional)")
	flag.Parse()

	configPath := *configFile
	if configPath == "" {
		configPath = filepath.Join(".", "config.yaml")
	}

	// Load configuration
	data, err := ioutil.ReadFile(configPath)
	if err != nil {
		fmt.Fprintf(os.Stderr, "Failed to read config file: %v\n", err)
		os.Exit(1)
	}

	cfg, err := config.Load(data)
	if err != nil {
		fmt.Fprintf(os.Stderr, "Failed to parse config: %v\n", err)
		os.Exit(1)
	}

	// Set up logging
	logger := log.New(os.Stdout, "[OmeAdapter] ", log.LstdFlags|log.Lshortfile)
	logger.Printf("Starting OvenMediaEngine WebRTC Adapter")
	logger.Printf("Connecting to OME: %s", cfg.OME.URL)

	// Create context for graceful shutdown
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	// Set up signal handling
	sigChan := make(chan os.Signal, 1)
	signal.Notify(sigChan, syscall.SIGINT, syscall.SIGTERM)

	// Create adapter
	adapter, err := newAdapter(cfg, logger)
	if err != nil {
		logger.Fatalf("Failed to create adapter: %v", err)
	}

	// Run adapter
	go adapter.run(ctx)

	// Wait for shutdown signal
	<-sigChan
	logger.Printf("Shutdown signal received")

	cancel()
	adapter.close()

	logger.Printf("Adapter stopped")
}

// adapter orchestrates the entire streaming process
type adapter struct {
	config     *config.Config
	logger     *log.Logger
	sigClient  *signaling.Client
	ffmpeg     *media.FFmpegManager
	pc         *webrtc.PeerConnection
	videoTrack *webrtc.TrackLocalStaticRTP
	audioTrack *webrtc.TrackLocalStaticRTP
	videoConn  net.PacketConn
	audioConn  net.PacketConn
	collector  *ice.CandidateCollector
	done       chan struct{}
}

func newAdapter(cfg *config.Config, logger *log.Logger) (*adapter, error) {
	// Create WebRTC peer connection configuration
	settingEngine := webrtc.SettingEngine{}

	// Create API with explicit codec registration.
	mediaEngine := &webrtc.MediaEngine{}
	if err := mediaEngine.RegisterDefaultCodecs(); err != nil {
		return nil, fmt.Errorf("failed to register default codecs: %w", err)
	}
	api := webrtc.NewAPI(
		webrtc.WithMediaEngine(mediaEngine),
		webrtc.WithSettingEngine(settingEngine),
	)

	// Create peer connection
	pc, err := api.NewPeerConnection(webrtc.Configuration{
		ICEServers: buildICEServers(cfg),
	})
	if err != nil {
		return nil, fmt.Errorf("failed to create peer connection: %w", err)
	}

	// Register outbound tracks before negotiation so answer SDP has active media sections.
	videoTrack, err := webrtc.NewTrackLocalStaticRTP(
		webrtc.RTPCodecCapability{MimeType: webrtc.MimeTypeH264, ClockRate: 90000},
		"video",
		"ome-adapter",
	)
	if err != nil {
		return nil, fmt.Errorf("failed to create video track: %w", err)
	}
	videoSender, err := pc.AddTrack(videoTrack)
	if err != nil {
		return nil, fmt.Errorf("failed to add video track: %w", err)
	}

	audioTrack, err := webrtc.NewTrackLocalStaticRTP(
		webrtc.RTPCodecCapability{MimeType: webrtc.MimeTypeOpus, ClockRate: 48000, Channels: 2},
		"audio",
		"ome-adapter",
	)
	if err != nil {
		return nil, fmt.Errorf("failed to create audio track: %w", err)
	}
	audioSender, err := pc.AddTrack(audioTrack)
	if err != nil {
		return nil, fmt.Errorf("failed to add audio track: %w", err)
	}

	go drainRTCP(videoSender)
	go drainRTCP(audioSender)

	// Create signaling client
	sigClient := signaling.NewClient(cfg.OME.URL, cfg.GetOMETimeout(), logger, cfg.Stats.Detailed)
	sigClient.SetPeerConnection(pc)

	// Allocate UDP ports for RTP reception before starting FFmpeg.
	videoConn, err := net.ListenPacket("udp4", "127.0.0.1:0")
	if err != nil {
		return nil, fmt.Errorf("failed to allocate video RTP port: %w", err)
	}
	audioConn, err := net.ListenPacket("udp4", "127.0.0.1:0")
	if err != nil {
		videoConn.Close()
		return nil, fmt.Errorf("failed to allocate audio RTP port: %w", err)
	}
	videoPort := videoConn.LocalAddr().(*net.UDPAddr).Port
	audioPort := audioConn.LocalAddr().(*net.UDPAddr).Port

	// Create FFmpeg manager
	ffmpegMgr := media.NewFFmpegManager(&cfg.FFmpeg, logger, cfg.Stats.Detailed)
	ffmpegMgr.SetRTPPorts(videoPort, audioPort)
	logger.Printf("Allocated RTP ports: video=%d audio=%d", videoPort, audioPort)

	return &adapter{
		config:    cfg,
		logger:    logger,
		sigClient: sigClient,
		ffmpeg:    ffmpegMgr,
		pc:        pc,
		videoTrack: videoTrack,
		audioTrack: audioTrack,
		videoConn: videoConn,
		audioConn: audioConn,
		done:      make(chan struct{}),
	}, nil
}

func drainRTCP(sender *webrtc.RTPSender) {
	if sender == nil {
		return
	}
	rtcpBuf := make([]byte, 1500)
	for {
		if _, _, err := sender.Read(rtcpBuf); err != nil {
			return
		}
	}
}

// pumpRTP reads raw RTP packets from a UDP socket and writes them into a Pion track.
func pumpRTP(conn net.PacketConn, track *webrtc.TrackLocalStaticRTP, label string, logger *log.Logger) {
	buf := make([]byte, 1500)
	for {
		n, _, err := conn.ReadFrom(buf)
		if err != nil {
			// Connection closed — normal shutdown.
			return
		}
		pkt := &rtp.Packet{}
		if err := pkt.Unmarshal(buf[:n]); err != nil {
			logger.Printf("Failed to parse RTP %s packet: %v", label, err)
			continue
		}
		if err := track.WriteRTP(pkt); err != nil {
			if err == io.ErrClosedPipe {
				return
			}
			logger.Printf("Failed to write RTP %s: %v", label, err)
		}
	}
}

func (a *adapter) run(ctx context.Context) {
	defer close(a.done)

	// Step 1: Connect to OME
	if err := a.sigClient.Connect(ctx); err != nil {
		a.logger.Fatalf("Failed to connect to OME: %v", err)
	}

	// Step 2: Request offer from OME
	offer, err := a.sigClient.RequestOffer(ctx)
	if err != nil {
		a.logger.Fatalf("Failed to request offer: %v", err)
	}

	a.logger.Printf("Received offer SDP (%d bytes)", len(offer.SDP))

	// Step 3: Set remote description (the offer from OME)
	if err := a.pc.SetRemoteDescription(*offer); err != nil {
		a.logger.Fatalf("Failed to set remote description: %v", err)
	}

	// Step 3.5: Apply candidates that arrived with the offer after remote SDP is set.
	a.sigClient.ApplyRemoteCandidates()

	// Step 4: Create and set local description (our answer)
	answer, err := a.pc.CreateAnswer(nil)
	if err != nil {
		a.logger.Fatalf("Failed to create answer: %v", err)
	}

	if err := a.pc.SetLocalDescription(answer); err != nil {
		a.logger.Fatalf("Failed to set local description: %v", err)
	}

	a.logger.Printf("Created answer SDP (%d bytes)", len(answer.SDP))

	// Step 5: Start collecting ICE candidates
	a.collector = ice.NewCandidateCollector(&a.config.ICE, a.pc, a.logger, a.config.Stats.Detailed)
	timeout := a.config.GetICEGatherTimeout()
	if err := a.collector.Start(timeout); err != nil {
		a.logger.Fatalf("Failed to start ICE gathering: %v", err)
	}

	// Step 6: Start FFmpeg
	if err := a.ffmpeg.Start(); err != nil {
		a.logger.Fatalf("Failed to start FFmpeg: %v", err)
	}

	// Start pumping RTP from UDP sockets into WebRTC tracks.
	go pumpRTP(a.videoConn, a.videoTrack, "video", a.logger)
	go pumpRTP(a.audioConn, a.audioTrack, "audio", a.logger)

	// Step 7: Wait for ICE gathering to complete
	a.logger.Printf("Waiting for ICE gathering to complete (timeout: %v)", timeout)
	<-a.collector.DoneChan()

	candidates := a.collector.GetCandidates()
	a.logger.Printf("ICE gathering complete, collected %d candidates", len(candidates))

	// Step 8: Send answer to OME first
	if err := a.sigClient.SendAnswer(&answer); err != nil {
		a.logger.Fatalf("Failed to send answer: %v", err)
	}

	// Step 9: Send gathered candidates to OME
	for _, candidate := range candidates {
		if err := a.sigClient.SendCandidate(candidate); err != nil {
			a.logger.Printf("Failed to send candidate: %v", err)
		}
	}

	a.logger.Printf("Signaling complete, waiting for connection...")

	// Step 10: Wait for connection establishment
	connectionCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()

	if err := a.waitForConnection(connectionCtx); err != nil {
		a.logger.Fatalf("Failed to establish connection: %v", err)
	}

	a.logger.Printf("WebRTC connection established, media streaming active")

	// Keep running until context is cancelled
	<-ctx.Done()

	// Close UDP connections to unblock pumpRTP goroutines.
	if a.videoConn != nil {
		a.videoConn.Close()
	}
	if a.audioConn != nil {
		a.audioConn.Close()
	}

	if err := a.ffmpeg.Stop(); err != nil {
		a.logger.Printf("Error stopping FFmpeg: %v", err)
	}

	if err := a.sigClient.Close(); err != nil {
		a.logger.Printf("Error closing signaling client: %v", err)
	}

	if err := a.pc.Close(); err != nil {
		a.logger.Printf("Error closing peer connection: %v", err)
	}
}

func (a *adapter) waitForConnection(ctx context.Context) error {
	connectionStateChan := make(chan webrtc.PeerConnectionState, 1)

	a.pc.OnConnectionStateChange(func(pcs webrtc.PeerConnectionState) {
		a.logger.Printf("Connection state changed: %s", pcs.String())
		select {
		case connectionStateChan <- pcs:
		default:
		}
	})

	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case state := <-connectionStateChan:
			switch state {
			case webrtc.PeerConnectionStateConnected:
				return nil
			case webrtc.PeerConnectionStateFailed, webrtc.PeerConnectionStateClosed:
				return fmt.Errorf("connection failed: %s", state.String())
			default:
				// Continue waiting
			}
		}
	}
}

func (a *adapter) close() {
	<-a.done
}

// buildICEServers creates ICE server configuration from config
func buildICEServers(cfg *config.Config) []webrtc.ICEServer {
	servers := []webrtc.ICEServer{}

	// Add STUN servers
	if len(cfg.ICE.Filtering.STUNServers) > 0 {
		for _, url := range cfg.ICE.Filtering.STUNServers {
			servers = append(servers, webrtc.ICEServer{
				URLs: []string{url},
			})
		}
	}

	// Add TURN servers
	for _, turn := range cfg.ICE.Filtering.TURNServers {
		servers = append(servers, webrtc.ICEServer{
			URLs:       turn.URLs,
			Username:   turn.Username,
			Credential: turn.Credential,
		})
	}

	return servers
}
