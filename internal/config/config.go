package config

import (
	"fmt"
	"time"

	"gopkg.in/yaml.v3"
)

// Config represents the application configuration
type Config struct {
	OME     OMEConfig     `yaml:"ome"`
	FFmpeg  FFmpegConfig  `yaml:"ffmpeg"`
	ICE     ICEConfig     `yaml:"ice"`
	Stats   StatsConfig   `yaml:"stats"`
}

// OMEConfig contains OvenMediaEngine connection settings
type OMEConfig struct {
	URL         string `yaml:"url"`
	Timeout     int    `yaml:"timeout"`
}

// FFmpegConfig contains FFmpeg process settings
type FFmpegConfig struct {
	Input   string             `yaml:"input"`
	Video   VideoConfig        `yaml:"video"`
	Audio   AudioConfig        `yaml:"audio"`
	Process FFmpegProcessConfig `yaml:"process"`
}

// VideoConfig contains video encoding settings
type VideoConfig struct {
	Copy    bool   `yaml:"copy"`    // Pass video through without re-encoding
	Codec   string `yaml:"codec"`
	Bitrate string `yaml:"bitrate"`
	Width   int    `yaml:"width"`
	Height  int    `yaml:"height"`
	FPS     int    `yaml:"fps"`
	Preset  string `yaml:"preset"`
	Profile string `yaml:"profile"`
}

// AudioConfig contains audio encoding settings
type AudioConfig struct {
	Copy       bool   `yaml:"copy"` // Pass audio through without re-encoding
	Codec      string `yaml:"codec"`
	Bitrate    string `yaml:"bitrate"`
	SampleRate int    `yaml:"sample_rate"`
	Channels   int    `yaml:"channels"`
}

// FFmpegProcessConfig contains FFmpeg process-level settings
type FFmpegProcessConfig struct {
	LogLevel        string `yaml:"log_level"`
	BufferSize      string `yaml:"buffer_size"`
	ThreadQueueSize int    `yaml:"thread_queue_size"`
}

// ICEConfig contains ICE candidate settings
type ICEConfig struct {
	GatherTimeout int              `yaml:"gather_timeout"`
	Filtering     ICEFilteringConf `yaml:"filtering"`
}

// ICEFilteringConf contains ICE candidate filtering options
type ICEFilteringConf struct {
	HostOnly      bool              `yaml:"host_only"`
	AddressTypes  AddressTypesConf  `yaml:"address_types"`
	STUNServers   []string          `yaml:"stun_servers"`
	TURNServers   []TURNServerConf  `yaml:"turn_servers"`
}

// AddressTypesConf specifies which address types to include
type AddressTypesConf struct {
	IPv4 bool `yaml:"ipv4"`
	IPv6 bool `yaml:"ipv6"`
}

// TURNServerConf contains TURN server configuration
type TURNServerConf struct {
	URLs       []string `yaml:"urls"`
	Username   string   `yaml:"username"`
	Credential string   `yaml:"credential"`
}

// StatsConfig contains statistics settings
type StatsConfig struct {
	Detailed  bool `yaml:"detailed"`
}

// Load reads and parses configuration from YAML data
func Load(data []byte) (*Config, error) {
	cfg := &Config{
		OME: OMEConfig{
			Timeout: 10,
		},
		ICE: ICEConfig{
			GatherTimeout: 3,
			Filtering: ICEFilteringConf{
				HostOnly: false,
				AddressTypes: AddressTypesConf{
					IPv4: true,
					IPv6: false,
				},
			},
		},
		Stats: StatsConfig{
			Detailed: true,
		},
	}

	if err := yaml.Unmarshal(data, cfg); err != nil {
		return nil, fmt.Errorf("failed to parse config: %w", err)
	}

	if err := cfg.Validate(); err != nil {
		return nil, err
	}

	return cfg, nil
}

// Validate checks configuration validity
func (c *Config) Validate() error {
	if c.OME.URL == "" {
		return fmt.Errorf("ome.url is required")
	}

	if c.FFmpeg.Input == "" {
		return fmt.Errorf("ffmpeg.input is required")
	}

	if c.FFmpeg.Video.Width <= 0 || c.FFmpeg.Video.Height <= 0 {
		return fmt.Errorf("ffmpeg.video.width and height must be positive")
	}

	if c.FFmpeg.Video.FPS <= 0 {
		return fmt.Errorf("ffmpeg.video.fps must be positive")
	}

	if c.FFmpeg.Audio.Channels <= 0 {
		return fmt.Errorf("ffmpeg.audio.channels must be positive")
	}

	if c.FFmpeg.Audio.SampleRate <= 0 {
		return fmt.Errorf("ffmpeg.audio.sample_rate must be positive")
	}

	if c.ICE.GatherTimeout < 1 {
		return fmt.Errorf("ice.gather_timeout must be at least 1 second")
	}

	return nil
}

// GetOMETimeout returns the OME timeout as a duration
func (c *Config) GetOMETimeout() time.Duration {
	return time.Duration(c.OME.Timeout) * time.Second
}

// GetICEGatherTimeout returns the ICE gather timeout as a duration
func (c *Config) GetICEGatherTimeout() time.Duration {
	return time.Duration(c.ICE.GatherTimeout) * time.Second
}
