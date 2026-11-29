import { finalizeEvent, generateSecretKey } from 'nostr-tools/pure';
import { Relay, type Subscription } from 'nostr-tools/relay';
import { NOSTR_EPHEMERAL_KIND } from './defaults';
import type { Envelope } from './envelope';

export type TransportState = 'connecting' | 'connected' | 'disconnected' | 'error';

export interface EndpointStatus {
  kind: 'nostr' | 'mqtt';
  url: string;
  state: TransportState;
  lastError?: string;
  updatedAt: number;
}

export interface Delivery {
  envelope: Envelope;
  sourceKind: 'nostr' | 'mqtt';
  sourceUrl: string;
  receivedAt: number;
}

export class NostrRelayWorker {
  readonly url: string;
  private readonly nostrSec: Uint8Array;
  private readonly subscribeTopics: string[];
  private readonly onDelivery: (d: Delivery) => void;
  private readonly onStatus: (st: EndpointStatus) => void;

  private relay: Relay | null = null;
  private sub: Subscription | null = null;
  private stopped = false;
  private backoffMs = 1000;
  private reconnectTimer: ReturnType<typeof setTimeout> | null = null;
  private status: EndpointStatus;

  constructor(
    url: string,
    subscribeTopics: string[],
    onDelivery: (d: Delivery) => void,
    onStatus: (st: EndpointStatus) => void,
  ) {
    this.url = url;
    this.nostrSec = generateSecretKey();
    this.subscribeTopics = subscribeTopics;
    this.onDelivery = onDelivery;
    this.onStatus = onStatus;
    this.status = {
      kind: 'nostr',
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
      kind: 'nostr',
      url: this.url,
      state,
      lastError,
      updatedAt: Date.now(),
    };
    this.onStatus(this.getStatus());
  }

  start(): void {
    this.stopped = false;
    this.backoffMs = 1000;
    void this.connectLoop();
  }

  stop(): void {
    this.stopped = true;
    if (this.reconnectTimer) {
      clearTimeout(this.reconnectTimer);
      this.reconnectTimer = null;
    }
    try {
      this.sub?.close();
    } catch {
      // ignore
    }
    try {
      this.relay?.close();
    } catch {
      // ignore
    }
    this.sub = null;
    this.relay = null;
    this.setStatus('disconnected');
  }

  private scheduleReconnect(errMsg: string): void {
    if (this.stopped) return;
    this.setStatus('error', errMsg);
    const delay = this.backoffMs;
    this.backoffMs = Math.min(this.backoffMs * 2, 30_000);
    this.reconnectTimer = setTimeout(() => {
      this.reconnectTimer = null;
      void this.connectLoop();
    }, delay);
  }

  private async connectLoop(): Promise<void> {
    if (this.stopped) return;
    this.setStatus('connecting');
    try {
      const relay = await Relay.connect(this.url, {
        enableReconnect: false,
      });
      if (this.stopped) {
        relay.close();
        return;
      }
      this.relay = relay;
      this.backoffMs = 1000;

      relay.onclose = () => {
        if (this.relay === relay) {
          this.relay = null;
          this.sub = null;
          this.scheduleReconnect('relay closed');
        }
      };

      this.sub = relay.subscribe(
        [
          {
            kinds: [NOSTR_EPHEMERAL_KIND],
            '#t': this.subscribeTopics,
          },
        ],
        {
          onevent: (evt) => {
            try {
              const env = JSON.parse(evt.content) as Envelope;
              if (env && env.id) {
                this.onDelivery({
                  envelope: env,
                  sourceKind: 'nostr',
                  sourceUrl: this.url,
                  receivedAt: Date.now(),
                });
              }
            } catch {
              // ignore non-MiniRemote payload
            }
          },
        },
      );

      this.setStatus('connected');
    } catch (err) {
      const msg = err instanceof Error ? err.message : String(err);
      this.scheduleReconnect(msg);
    }
  }

  async publish(targetTopic: string, envJson: string): Promise<void> {
    if (!this.relay || !this.relay.connected) {
      throw new Error(`nostr relay ${this.url} not connected`);
    }
    const event = finalizeEvent(
      {
        kind: NOSTR_EPHEMERAL_KIND,
        created_at: Math.floor(Date.now() / 1000),
        tags: [['t', targetTopic]],
        content: envJson,
      },
      this.nostrSec,
    );
    await this.relay.publish(event);
  }
}
