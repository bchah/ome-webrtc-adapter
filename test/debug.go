package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"log"
	"net/url"
	"os"
	"time"

	"github.com/gorilla/websocket"
)

func main() {
	wsURL := flag.String("url", "", "WebSocket URL to OME (e.g., ws://localhost:3333/app/stream)")
	flag.Parse()

	if *wsURL == "" {
		fmt.Fprintf(os.Stderr, "Usage: debug -url <websocket_url>\n")
		os.Exit(1)
	}

	// Validate URL
	u, err := url.Parse(*wsURL)
	if err != nil {
		log.Fatalf("Invalid URL: %v", err)
	}

	if u.Scheme != "ws" && u.Scheme != "wss" {
		log.Fatalf("URL must use ws:// or wss:// scheme, got: %s", u.Scheme)
	}

	fmt.Printf("Connecting to: %s\n", *wsURL)

	// Dial WebSocket
	dialer := websocket.Dialer{
		HandshakeTimeout: 10 * time.Second,
	}

	conn, resp, err := dialer.Dial(*wsURL, nil)
	if err != nil {
		log.Fatalf("Failed to connect: %v", err)
	}
	defer conn.Close()

	log.Printf("Connected! Response status: %d", resp.StatusCode)

	// Send request_offer
	requestOffer := map[string]interface{}{
		"command": "request_offer",
		"id":      1,
	}

	fmt.Println("\n=== Sending request_offer ===")
	data, _ := json.MarshalIndent(requestOffer, "", "  ")
	fmt.Println(string(data))

	if err := conn.WriteJSON(requestOffer); err != nil {
		log.Fatalf("Failed to send: %v", err)
	}

	// Read response with timeout
	conn.SetReadDeadline(time.Now().Add(12 * time.Second))

	fmt.Println("\n=== Waiting for response (12 seconds timeout) ===")

	for {
		var rawMsg json.RawMessage
		if err := conn.ReadJSON(&rawMsg); err != nil {
			log.Fatalf("Read error: %v", err)
		}

		fmt.Printf("\n=== Received message ===\n")
		fmt.Println(string(rawMsg))

		// Try to pretty-print
		var pretty interface{}
		if err := json.Unmarshal(rawMsg, &pretty); err == nil {
			prettyData, _ := json.MarshalIndent(pretty, "", "  ")
			fmt.Printf("\n=== Pretty-printed ===\n%s\n", string(prettyData))
		}
	}
}
