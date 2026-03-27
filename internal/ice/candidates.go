package ice

import (
	"fmt"
	"log"
	"net"
	"sync"
	"time"

	"github.com/pion/webrtc/v3"
	"github.com/streamwell/ome-webrtc-adapter/internal/config"
)

// CandidateCollector manages ICE candidate collection
type CandidateCollector struct {
	config     *config.ICEConfig
	pc         *webrtc.PeerConnection
	candidates []*webrtc.ICECandidate
	mu         sync.Mutex
	logger     *log.Logger
	detailedLogs bool
	done       bool
	doneChan   chan struct{}
	doneOnce   sync.Once
}

// NewCandidateCollector creates a new ICE candidate collector
func NewCandidateCollector(cfg *config.ICEConfig, pc *webrtc.PeerConnection, logger *log.Logger, detailedLogs bool) *CandidateCollector {
	return &CandidateCollector{
		config:       cfg,
		pc:           pc,
		logger:       logger,
		detailedLogs: detailedLogs,
		doneChan:     make(chan struct{}),
	}
}

// Start begins collecting ICE candidates
func (cc *CandidateCollector) Start(timeout time.Duration) error {
	candidateChan := make(chan *webrtc.ICECandidate, 32)

	pc := cc.pc
	if pc == nil {
		return fmt.Errorf("peer connection not set")
	}

	// Set up handlers
	pc.OnICECandidate(func(candidate *webrtc.ICECandidate) {
		if candidate == nil {
			// Gathering complete
			cc.logger.Printf("ICE gathering complete")
			cc.markDone()
			return
		}

		select {
		case candidateChan <- candidate:
		default:
			if cc.detailedLogs {
				cc.logger.Printf("Dropping ICE candidate because queue is full")
			}
		}
	})

	// Collect candidates in goroutine
	go func() {
		timer := time.NewTimer(timeout)
		defer timer.Stop()

		for {
			select {
			case <-cc.doneChan:
				// Gathering already completed (e.g. OnICECandidate(nil)); stop the timeout loop.
				return

			case <-timer.C:
				cc.logger.Printf("ICE candidate gathering timeout after %v", timeout)
				cc.markDone()
				return

			case candidate := <-candidateChan:
				if candidate != nil {
					if cc.shouldIncludeCandidate(candidate) {
						cc.mu.Lock()
						cc.candidates = append(cc.candidates, candidate)
						cc.mu.Unlock()
						if cc.detailedLogs {
							cc.logger.Printf("Collected ICE candidate: %s", candidate.Address)
						}
					}
				}
			}
		}
	}()

	return nil
}

func (cc *CandidateCollector) markDone() {
	cc.doneOnce.Do(func() {
		cc.mu.Lock()
		cc.done = true
		cc.mu.Unlock()
		close(cc.doneChan)
	})
}

// GetCandidates returns all collected candidates
func (cc *CandidateCollector) GetCandidates() []*webrtc.ICECandidate {
	cc.mu.Lock()
	defer cc.mu.Unlock()

	result := make([]*webrtc.ICECandidate, len(cc.candidates))
	copy(result, cc.candidates)
	return result
}

// IsDone returns whether ICE gathering is complete
func (cc *CandidateCollector) IsDone() bool {
	cc.mu.Lock()
	defer cc.mu.Unlock()
	return cc.done
}

// DoneChan returns a channel that closes when gathering is complete
func (cc *CandidateCollector) DoneChan() <-chan struct{} {
	return cc.doneChan
}

// shouldIncludeCandidate checks if a candidate matches filtering criteria
func (cc *CandidateCollector) shouldIncludeCandidate(candidate *webrtc.ICECandidate) bool {
	if candidate == nil {
		return false
	}

	// If host_only is enabled, skip non-host candidates
	if cc.config.Filtering.HostOnly {
		typStr := candidate.Typ.String()
		if typStr != "host" {
			if cc.detailedLogs {
				cc.logger.Printf("Filtering out non-host candidate: %s (%s)", candidate.Address, typStr)
			}
			return false
		}
	}

	// Check address type filtering
	if candidate.Address == "" {
		return false
	}

	// Simple IPv4/IPv6 detection
	isIPv6 := isIPv6Address(candidate.Address)
	
	if isIPv6 && !cc.config.Filtering.AddressTypes.IPv6 {
		if cc.detailedLogs {
			cc.logger.Printf("Filtering out IPv6 candidate: %s", candidate.Address)
		}
		return false
	}

	if !isIPv6 && !cc.config.Filtering.AddressTypes.IPv4 {
		if cc.detailedLogs {
			cc.logger.Printf("Filtering out IPv4 candidate: %s", candidate.Address)
		}
		return false
	}

	return true
}

// isIPv6Address checks if an address is IPv6
func isIPv6Address(addr string) bool {
	ip := net.ParseIP(addr)
	if ip == nil {
		return false
	}
	return ip.To4() == nil
}
