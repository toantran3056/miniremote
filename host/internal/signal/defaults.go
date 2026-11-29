package signal

const (
	// NostrEphemeralKind is the NIP-01 ephemeral event kind used for MiniRemote signaling.
	NostrEphemeralKind = 25050
)

// DefaultNostrRelays lists public Nostr relays tested for ephemeral kind 25050 signaling.
// Updated after live verification with `mrhost.exe diag --signal`.
var DefaultNostrRelays = []string{
	"wss://nos.lol",
	"wss://nostr.mom",
	"wss://relay.snort.social",
	"wss://relay.primal.net",
}

// DefaultMQTTBrokers lists public MQTT-over-WSS brokers tested for MiniRemote signaling.
// Updated after live verification with `mrhost.exe diag --signal`.
var DefaultMQTTBrokers = []string{
	"wss://broker.emqx.io:8084/mqtt",
	"wss://broker.hivemq.com:8884/mqtt",
	"wss://test.mosquitto.org:8081",
}

// MQTTTopicHostIn returns the MQTT topic Host subscribes to for incoming messages.
func MQTTTopicHostIn(hostTopic string) string {
	return "mr1/" + hostTopic + "/in"
}

// MQTTTopicControllerIn returns the MQTT topic Controller subscribes to for Host replies.
func MQTTTopicControllerIn(hostTopic, ctrlTopic string) string {
	return "mr1/" + hostTopic + "/" + ctrlTopic
}

// MQTTTopicPresence returns the MQTT topic for Host presence heartbeats.
func MQTTTopicPresence(hostTopic string) string {
	return "mr1/" + hostTopic + "/presence"
}
