package version

import "strings"

// Channel is the release train a version belongs to. A prerelease identifier
// such as -rc.2 names its train; a version without one is stable.
type Channel string

const (
	ChannelStable  Channel = "stable"
	ChannelRC      Channel = "rc"
	ChannelBeta    Channel = "beta"
	ChannelAlpha   Channel = "alpha"
	ChannelUnknown Channel = "unknown"
)

// ChannelOf reads the channel from a version string. An empty version is
// treated as stable so callers without version metadata keep the old policy.
func ChannelOf(value string) Channel {
	trimmed := strings.TrimSpace(value)
	if trimmed == "" {
		return ChannelStable
	}
	withoutBuild := strings.SplitN(Normalize(trimmed), "+", 2)[0]
	index := strings.Index(withoutBuild, "-")
	if index < 0 {
		return ChannelStable
	}
	prerelease := withoutBuild[index+1:]
	if prerelease == "" {
		return ChannelStable
	}
	switch first := strings.ToLower(strings.SplitN(prerelease, ".", 2)[0]); first {
	case "alpha":
		return ChannelAlpha
	case "beta":
		return ChannelBeta
	case "rc":
		return ChannelRC
	default:
		return ChannelUnknown
	}
}

// ParseChannel reads a channel name from configuration or metadata.
func ParseChannel(value string) (Channel, bool) {
	channel := Channel(strings.ToLower(strings.TrimSpace(value)))
	return channel, channel.Known()
}

// Known reports whether the channel is one this worker understands.
func (channel Channel) Known() bool {
	switch channel {
	case ChannelStable, ChannelRC, ChannelBeta, ChannelAlpha:
		return true
	default:
		return false
	}
}

// String returns the channel as it appears in metadata.
func (channel Channel) String() string { return string(channel) }
