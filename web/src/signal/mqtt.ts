import mqtt, { type MqttClient } from 'mqtt';
import type { Envelope } from './envelope';
import type { Delivery, EndpointStatus, TransportState } from './nostr';

export class MqttBrokerWorker {
  readonly url: string;
  private readonly subscribeTopics: string[];
  private readonly onDelivery: (d: Delivery) => void;
  private readonly onStatus: (st: EndpointStatus) => void;

  private client: MqttClient | null = null;
  private stopped = false;
  private status: EndpointStatus;

  constructor(
    url: string,
    subscribeTopics: string[],
    onDelivery: (d: Delivery) => void,
    onStatus: (st: EndpointStatus) => void,
  ) {
    this.url = url;
    this.subscribeTopics = subscribeTopics;
    this.onDelivery = onDelivery;
    this.onStatus = onStatus;
    this.status = {
      kind: 'mqtt',
      url,
      state: 'disconnected',
      updatedAt: Date.now(),
    };
  }

  getStatus(): EndpointStatus {
    return { ...this.status };
  }

  private setStatus(state: TransportState, lastError?: string): void {
    this.status = {
      kind: 'mqtt',
      url: this.url,
      state,
      lastError,
      updatedAt: Date.now(),
    };
    this.onStatus(this.getStatus());
  }

  start(): void {
    this.stopped = false;
    this.setStatus('connecting');

    const rand = Math.random().toString(16).slice(2, 10);
    const client = mqtt.connect(this.url, {
      clientId: `mr-web-${rand}`,
      clean: true,
      keepalive: 30,
      connectTimeout: 10_000,
      reconnectPeriod: 5_000,
    });
    this.client = client;

    client.on('connect', () => {
      if (this.stopped) return;
      for (const topic of this.subscribeTopics) {
        client.subscribe(topic, { qos: 1 });
      }
      this.setStatus('connected');
    });

    client.on('reconnect', () => {
      if (this.stopped) return;
      this.setStatus('connecting');
    });

    client.on('error', (err) => {
      if (this.stopped) return;
      this.setStatus('error', err.message || 'mqtt error');
    });

    client.on('offline', () => {
      if (this.stopped) return;
      this.setStatus('error', 'offline');
    });

    client.on('message', (_topic, payload) => {
      if (this.stopped) return;
      try {
        const text = new TextDecoder().decode(payload);
        const env = JSON.parse(text) as Envelope;
        if (env && env.id) {
          this.onDelivery({
            envelope: env,
            sourceKind: 'mqtt',
            sourceUrl: this.url,
            receivedAt: Date.now(),
          });
        }
      } catch {
        // ignore invalid payload
      }
    });
  }

  stop(): void {
    this.stopped = true;
    if (this.client) {
      try {
        this.client.end(true);
      } catch {
        // ignore
      }
      this.client = null;
    }
    this.setStatus('disconnected');
  }

  publish(topic: string, envJson: string): Promise<void> {
    return new Promise((resolve, reject) => {
      if (!this.client || !this.client.connected) {
        reject(new Error(`mqtt broker ${this.url} not connected`));
        return;
      }
      this.client.publish(topic, envJson, { qos: 1, retain: false }, (err) => {
        if (err) reject(err);
        else resolve();
      });
    });
  }
}
