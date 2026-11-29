export const NOSTR_EPHEMERAL_KIND = 25050;

// Updated after live verification via `mrhost.exe diag --signal`.
export const DEFAULT_NOSTR_RELAYS: string[] = [
  'wss://nos.lol',
  'wss://nostr.mom',
  'wss://relay.snort.social',
  'wss://relay.primal.net',
];

export const DEFAULT_MQTT_BROKERS: string[] = [
  'wss://broker.emqx.io:8084/mqtt',
  'wss://broker.hivemq.com:8884/mqtt',
  'wss://test.mosquitto.org:8081',
];

export function mqttTopicHostIn(hostTopic: string): string {
  return `mr1/${hostTopic}/in`;
}

export function mqttTopicControllerIn(hostTopic: string, ctrlTopic: string): string {
  return `mr1/${hostTopic}/${ctrlTopic}`;
}

export function mqttTopicPresence(hostTopic: string): string {
  return `mr1/${hostTopic}/presence`;
}
