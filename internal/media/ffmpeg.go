package media

import (
	"fmt"
	"io"
	"log"
	"os"
	"os/exec"
	"strconv"
	"strings"

	"github.com/streamwell/ome-webrtc-adapter/internal/config"
)

// FFmpegManager handles FFmpeg process execution
type FFmpegManager struct {
	config       *config.FFmpegConfig
	cmd          *exec.Cmd
	stderr       io.ReadCloser
	logger       *log.Logger
	detailedLogs bool
	running      bool
	videoRTPPort int
	audioRTPPort int
}

// NewFFmpegManager creates a new FFmpeg process manager
func NewFFmpegManager(cfg *config.FFmpegConfig, logger *log.Logger, detailedLogs bool) *FFmpegManager {
	return &FFmpegManager{
		config:       cfg,
		logger:       logger,
		detailedLogs: detailedLogs,
	}
}

// SetRTPPorts sets the UDP ports FFmpeg will send video and audio RTP to.
// Must be called before Start().
func (fm *FFmpegManager) SetRTPPorts(videoPort, audioPort int) {
	fm.videoRTPPort = videoPort
	fm.audioRTPPort = audioPort
}

// Start begins FFmpeg process outputting RTP streams to the configured UDP ports.
func (fm *FFmpegManager) Start() error {
	if fm.running {
		return fmt.Errorf("FFmpeg process already running")
	}
	if fm.videoRTPPort == 0 || fm.audioRTPPort == 0 {
		return fmt.Errorf("RTP ports not set; call SetRTPPorts before Start")
	}

	args := fm.buildFFmpegArgs()

	if fm.detailedLogs {
		fm.logger.Printf("Starting FFmpeg with args: %v", args)
	} else {
		fm.logger.Printf("Starting FFmpeg")
	}

	fm.cmd = exec.Command("ffmpeg", args...)

	// Capture stderr for logging
	var err error
	fm.stderr, err = fm.cmd.StderrPipe()
	if err != nil {
		return fmt.Errorf("failed to setup stderr pipe: %w", err)
	}

	if err := fm.cmd.Start(); err != nil {
		return fmt.Errorf("failed to start FFmpeg: %w", err)
	}

	fm.running = true
	fm.logger.Printf("FFmpeg process started (PID: %d)", fm.cmd.Process.Pid)

	// Start logging stderr
	go fm.logStderr()

	return nil
}

// Stop terminates the FFmpeg process
func (fm *FFmpegManager) Stop() error {
	if !fm.running || fm.cmd == nil || fm.cmd.Process == nil {
		return fmt.Errorf("FFmpeg not running")
	}

	fm.logger.Printf("Stopping FFmpeg process (PID: %d)", fm.cmd.Process.Pid)

	if err := fm.cmd.Process.Signal(os.Interrupt); err != nil {
		fm.logger.Printf("Failed to send interrupt signal: %v", err)
		// Try force kill
		if err := fm.cmd.Process.Kill(); err != nil {
			return fmt.Errorf("failed to kill FFmpeg: %w", err)
		}
	}

	if err := fm.cmd.Wait(); err != nil {
		// Process may exit with error code, which is okay
		fm.logger.Printf("FFmpeg exited with status: %v", err)
	}

	fm.running = false

	if fm.stderr != nil {
		fm.stderr.Close()
	}

	return nil
}

// IsRunning returns whether FFmpeg is currently running
func (fm *FFmpegManager) IsRunning() bool {
	return fm.running
}

// buildFFmpegArgs constructs the FFmpeg command line arguments.
// Produces two separate RTP outputs: video → videoRTPPort, audio → audioRTPPort.
func (fm *FFmpegManager) buildFFmpegArgs() []string {
	args := []string{}

	// Global options first
	args = append(args, "-loglevel", fm.config.Process.LogLevel)

	// Input options (e.g. -re, -stream_loop -1)
	args = append(args, "-re", "-stream_loop", "-1")

	// Per-input: thread queue size
	args = append(args, "-thread_queue_size", strconv.Itoa(fm.config.Process.ThreadQueueSize))

	// Input file/URL
	args = append(args, "-i", fm.config.Input)

	// --- Video output ---
	args = append(args, "-map", "0:v")
	if fm.config.Video.Copy {
		args = append(args, "-vcodec", "copy")
	} else {
		args = append(args, "-vcodec", fm.config.Video.Codec)
		args = append(args, "-b:v", fm.config.Video.Bitrate)
		args = append(args, "-s", fmt.Sprintf("%dx%d", fm.config.Video.Width, fm.config.Video.Height))
		args = append(args, "-r", strconv.Itoa(fm.config.Video.FPS))
		args = append(args, "-preset", fm.config.Video.Preset)
		if strings.Contains(fm.config.Video.Codec, "libx264") && fm.config.Video.Profile != "" {
			args = append(args, "-profile:v", fm.config.Video.Profile)
		}
		args = append(args, "-bufsize", fm.config.Process.BufferSize)
	}
	args = append(args, "-f", "rtp")
	args = append(args, fmt.Sprintf("rtp://127.0.0.1:%d", fm.videoRTPPort))

	// --- Audio output ---
	args = append(args, "-map", "0:a")
	if fm.config.Audio.Copy {
		args = append(args, "-acodec", "copy")
	} else {
		args = append(args, "-acodec", fm.config.Audio.Codec)
		args = append(args, "-b:a", fm.config.Audio.Bitrate)
		args = append(args, "-ar", strconv.Itoa(fm.config.Audio.SampleRate))
		args = append(args, "-ac", strconv.Itoa(fm.config.Audio.Channels))
	}
	args = append(args, "-f", "rtp")
	args = append(args, fmt.Sprintf("rtp://127.0.0.1:%d", fm.audioRTPPort))

	// Log the final command if detailed logs enabled
	if fm.detailedLogs {
		fm.logger.Printf("Constructed FFmpeg command: ffmpeg %s", strings.Join(args, " "))
	}

	return args
}

// logStderr logs FFmpeg stderr output for diagnostics
func (fm *FFmpegManager) logStderr() {
	if fm.stderr == nil {
		return
	}

	buf := make([]byte, 1024)
	for fm.running {
		n, err := fm.stderr.Read(buf)
		if err != nil && err != io.EOF {
			break
		}

		if n > 0 {
			output := strings.TrimSpace(string(buf[:n]))
			if output != "" {
				if fm.detailedLogs || isImportantFFmpegLine(output) {
					fm.logger.Printf("[FFmpeg] %s", output)
				}
			}
		}

		if err == io.EOF {
			break
		}
	}
}

func isImportantFFmpegLine(output string) bool {
	lower := strings.ToLower(output)
	return strings.Contains(lower, "error") ||
		strings.Contains(lower, "failed") ||
		strings.Contains(lower, "invalid") ||
		strings.Contains(lower, "could not")
}
