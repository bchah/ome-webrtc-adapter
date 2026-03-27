package signaling

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"strings"
	"sync"
	"time"

	"github.com/gorilla/websocket"
	"github.com/pion/webrtc/v3"
)

// MessageType represents the type of signaling message
type MessageType string

const (
	MessageTypeRequestOffer MessageType = "request_offer"
	MessageTypeOffer        MessageType = "offer"
	MessageTypeAnswer       MessageType = "answer"
	MessageTypeCandidate    MessageType = "candidate"
)

// Message represents a signaling message
type Message struct {
	Command    string            `json:"command"`
	ID         interface{}       `json:"id"`
	PeerID     interface{}       `json:"peer_id,omitempty"`
	Code       int               `json:"code,omitempty"`
	Error      string            `json:"error,omitempty"`
	Result     interface{}       `json:"result,omitempty"`
	Candidates []CandidateData   `json:"candidates,omitempty"`
	Type       string            `json:"type,omitempty"`
	SDP        interface{}       `json:"sdp,omitempty"`
	IceServers []interface{}     `json:"ice_servers,omitempty"`
}

// Result contains the result of a command (deprecated, use Message fields directly)
type Result struct {
	Type       string            `json:"type"`
	SDP        string            `json:"sdp"`
	Candidates []CandidateData   `json:"candidates"`
}

// CandidateData represents an ICE candidate
type CandidateData struct {
	Candidate        string `json:"candidate"`
	SDPMLineIndex    uint16 `json:"sdpMLineIndex"`
	SDPMid           string `json:"sdpMid"`
}

// Client handles WebSocket communication with OvenMediaEngine
type Client struct {
	url              string
	timeout          time.Duration
	conn             *websocket.Conn
	pc               *webrtc.PeerConnection
	
	// Channels for communication
	offeredChan      chan *webrtc.SessionDescription
	candidateChan    chan *webrtc.ICECandidate
	errorChan        chan error
	closeChan        chan struct{}
	
	// Synchronization
	mu               sync.Mutex
	lastMessageID    int
	offerReceived    chan *Result  // Single channel for offer response (ID match not needed)
	offerError       chan error    // Signals immediate failure when OME returns an error
	gatheringDone    chan struct{}
	answerSent       bool
	offerID          interface{}   // OME session ID that must be echoed in candidate/answer
	peerID           interface{}   // Store peer ID from OME
	pendingRemoteCandidates []CandidateData
	
	// Logging
	logger           *log.Logger
	detailedLogs     bool
}

// NewClient creates a new signaling client
func NewClient(url string, timeout time.Duration, logger *log.Logger, detailedLogs bool) *Client {
	return &Client{
		url:           url,
		timeout:       timeout,
		offeredChan:   make(chan *webrtc.SessionDescription, 1),
		candidateChan: make(chan *webrtc.ICECandidate, 100),
		errorChan:     make(chan error, 10),
		closeChan:     make(chan struct{}),
		offerReceived: make(chan *Result, 1),
		offerError:    make(chan error, 1),
		gatheringDone: make(chan struct{}),
		logger:        logger,
		detailedLogs:  detailedLogs,
	}
}

// Connect establishes WebSocket connection to OME
func (c *Client) Connect(ctx context.Context) error {
	dialer := websocket.Dialer{
		HandshakeTimeout: c.timeout,
	}

	conn, _, err := dialer.DialContext(ctx, c.url, nil)
	if err != nil {
		return fmt.Errorf("failed to connect to OME: %w", err)
	}

	c.conn = conn
	c.logger.Printf("Connected to OME at %s", c.url)

	// Start message reading loop
	go c.readLoop()

	return nil
}

// Close closes the WebSocket connection
func (c *Client) Close() error {
	close(c.closeChan)
	if c.conn != nil {
		return c.conn.Close()
	}
	return nil
}

// RequestOffer sends a request_offer command to OME
func (c *Client) RequestOffer(ctx context.Context) (*webrtc.SessionDescription, error) {
	c.mu.Lock()
	c.lastMessageID++
	idNum := c.lastMessageID
	c.mu.Unlock()

	msg := Message{
		Command: string(MessageTypeRequestOffer),
		ID:      idNum,
	}

	if err := c.send(msg); err != nil {
		return nil, err
	}

	c.logger.Printf("Sent request_offer (ID: %d), waiting for offer response...", idNum)

	// Wait for offer response
	// Note: OME will respond with its own peer_id, not matching our request ID
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-time.After(c.timeout):
		return nil, fmt.Errorf("timeout waiting for offer")
	case err := <-c.offerError:
		return nil, err
	case result := <-c.offerReceived:
		if result == nil {
			return nil, fmt.Errorf("received nil offer")
		}

		sdpStr := extractSDPString(result.SDP)
		if sdpStr == "" {
			return nil, fmt.Errorf("failed to extract SDP from offer")
		}

		offer := &webrtc.SessionDescription{
			Type: webrtc.SDPTypeOffer,
			SDP:  sdpStr,
		}

		c.logger.Printf("Received offer SDP (%d bytes) from peer %v", len(sdpStr), c.peerID)

		c.mu.Lock()
		c.pendingRemoteCandidates = append([]CandidateData(nil), result.Candidates...)
		c.mu.Unlock()

		return offer, nil
	}
}

// ApplyRemoteCandidates applies candidates received with OME's offer.
// This must be called only after SetRemoteDescription succeeds.
func (c *Client) ApplyRemoteCandidates() {
	c.mu.Lock()
	candidates := append([]CandidateData(nil), c.pendingRemoteCandidates...)
	c.mu.Unlock()

	for _, cand := range candidates {
		if cand.Candidate == "" {
			continue
		}

		var sdpMid *string
		if cand.SDPMid != "" {
			sdpMid = &cand.SDPMid
		}

		line := cand.SDPMLineIndex
		if err := c.pc.AddICECandidate(webrtc.ICECandidateInit{
			Candidate:     cand.Candidate,
			SDPMLineIndex: &line,
			SDPMid:        sdpMid,
		}); err != nil {
			c.logger.Printf("Failed to add ICE candidate from offer: %v", err)
		} else if c.detailedLogs {
			c.logger.Printf("Added ICE candidate from offer: %s", cand.Candidate)
		}
	}
}

// SendAnswer sends the answer SDP back to OME
func (c *Client) SendAnswer(answer *webrtc.SessionDescription) error {
	c.mu.Lock()
	if c.answerSent {
		c.mu.Unlock()
		return fmt.Errorf("answer already sent")
	}
	c.answerSent = true
	c.mu.Unlock()

	msg := Message{
		Command: string(MessageTypeAnswer),
		ID:      c.offerID,
		SDP: map[string]string{
			"type": "answer",
			"sdp":  answer.SDP,
		},
	}

	if err := c.send(msg); err != nil {
		return err
	}

	c.logger.Printf("Sent answer SDP")
	return nil
}

// SendCandidate sends a single ICE candidate to OME
func (c *Client) SendCandidate(candidate *webrtc.ICECandidate) error {
	if candidate == nil {
		return fmt.Errorf("candidate is nil")
	}

	init := candidate.ToJSON()
	candData := CandidateData{
		Candidate:     init.Candidate,
		SDPMLineIndex: *init.SDPMLineIndex,
		SDPMid:        *init.SDPMid,
	}

	msg := Message{
		Command:    string(MessageTypeCandidate),
		ID:         c.offerID,
		Candidates: []CandidateData{candData},
	}

	return c.send(msg)
}

// SetPeerConnection sets the WebRTC peer connection
func (c *Client) SetPeerConnection(pc *webrtc.PeerConnection) {
	c.pc = pc
}

// CandidateChan returns the channel for receiving ICE candidates
func (c *Client) CandidateChan() <-chan *webrtc.ICECandidate {
	return c.candidateChan
}

// ErrorChan returns the channel for receiving errors
func (c *Client) ErrorChan() <-chan error {
	return c.errorChan
}

// GatheringDoneChan returns a channel that closes when ICE gathering is complete
func (c *Client) GatheringDoneChan() <-chan struct{} {
	return c.gatheringDone
}

// Private methods

func (c *Client) send(msg Message) error {
	if c.conn == nil {
		return fmt.Errorf("websocket not connected")
	}

	if c.detailedLogs {
		// Log the message being sent (as JSON)
		msgJSON, _ := json.Marshal(msg)
		c.logger.Printf("Sending message: %s", string(msgJSON))
	}

	return c.conn.WriteJSON(msg)
}

func (c *Client) readLoop() {
	for {
		select {
		case <-c.closeChan:
			return
		default:
		}

		// First read raw JSON to log it
		var rawMsg json.RawMessage
		err := c.conn.ReadJSON(&rawMsg)
		if err != nil {
			c.errorChan <- fmt.Errorf("websocket read error: %w", err)
			return
		}

		if c.detailedLogs {
			c.logger.Printf("Received raw message: %s", string(rawMsg))
		}

		// Now parse the message
		msg := &Message{}
		if err := json.Unmarshal(rawMsg, msg); err != nil {
			c.logger.Printf("Failed to parse message: %v", err)
			continue
		}

		if c.detailedLogs {
			c.logger.Printf("Received message: command=%s", msg.Command)
		}

		c.handleMessage(msg)
	}
}

func (c *Client) handleMessage(msg *Message) {
	c.mu.Lock()
	defer c.mu.Unlock()

	if c.detailedLogs {
		c.logger.Printf("Message received: command=%s, code=%d, peer_id=%v", msg.Command, msg.Code, msg.PeerID)
	}

	// If this is an error response (no command, has code != 200 or has error field), fail fast.
	if msg.Command == "" && (msg.Code != 0 || msg.Error != "") {
		errMsg := msg.Error
		if errMsg == "" {
			errMsg = fmt.Sprintf("OME returned code %d", msg.Code)
		}
		c.logger.Printf("OME error response: code=%d, error=%s", msg.Code, errMsg)
		select {
		case c.offerError <- fmt.Errorf("OME error (code %d): %s", msg.Code, errMsg):
		default:
		}
		return
	}

	// If this is an offer response from OME (match by command, not ID since OME generates its own ID)
	if msg.Command == "offer" && msg.Code == 200 {
		// Store the peer ID for later use
		c.peerID = msg.PeerID
		c.offerID = msg.ID
		
		// Extract SDP and candidates from the message
		result := &Result{
			Type:       msg.Type,
			SDP:        extractSDPString(msg.SDP),
			Candidates: msg.Candidates,
		}
		
		if c.detailedLogs {
			c.logger.Printf("Received offer with code=%d, id=%v, peer_id=%v, %d candidates", msg.Code, msg.ID, msg.PeerID, len(msg.Candidates))
		}
		
		// Send to the waiting channel (non-blocking if nobody is waiting)
		select {
		case c.offerReceived <- result:
			if c.detailedLogs {
				c.logger.Printf("Offer sent to waiting handler")
			}
		default:
			c.logger.Printf("Warning: offer received but nobody was waiting")
		}
	}

	// Handle incoming candidates from OME
	if c.detailedLogs && msg.Command == "candidate" && len(msg.Candidates) > 0 {
		c.logger.Printf("Received %d candidates from OME", len(msg.Candidates))
	}
}

// extractSDPString extracts SDP string from various possible formats
// OME returns SDP as either:
// - Plain string: "v=0\r\n..."
// - Nested object: {"sdp": "v=0\r\n...", "type": "offer"}
func extractSDPString(sdp interface{}) string {
	if sdp == nil {
		return ""
	}
	
	// Format 1: Plain string
	if str, ok := sdp.(string); ok {
		if strings.HasPrefix(str, "v=") || strings.HasPrefix(str, "v=\r") {
			return str
		}
	}
	
	// Format 2: Nested object {"sdp": "...", "type": "..."}
	if m, ok := sdp.(map[string]interface{}); ok {
		// Look for "sdp" field which contains the actual SDP string
		if sdpVal, ok := m["sdp"]; ok {
			if str, ok := sdpVal.(string); ok {
				return str
			}
		}
	}
	
	return ""
}
