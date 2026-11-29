import { type Envelope, ReplayCache } from './envelope';
import { MqttBrokerWorker } from './mqtt';
import { type Delivery, type EndpointStatus, NostrRelayWorker } from './nostr';

export interface MuxConfig {
  nostrRelays: string[];
  mqttBrokers: string[];
  nostrSubTopics: string[];
  mqttSubTopics: string[];
  onMessage: (d: Delivery) => void;
  onArrival?: (d: Delivery, isDuplicate: boolean) => void;
  onStatusChange?: (statuses: EndpointStatus[]) => void;
}

export class SignalMultiplexer {
  private readonly nostrWorkers: NostrRelayWorker[] = [];
  private readonly mqttWorkers: MqttBrokerWorker[] = [];
  private readonly dedupe = new ReplayCache();
  private readonly onMessage: (d: Delivery) => void;
  private readonly onArrival?: (d: Delivery, isDuplicate: boolean) => void;
  private readonly onStatusChange?: (statuses: EndpointStatus[]) => void;

  constructor(cfg: MuxConfig) {
    this.onMessage = cfg.onMessage;
    this.onArrival = cfg.onArrival;
    this.onStatusChange = cfg.onStatusChange;

    const handleStatus = () => {
      this.onStatusChange?.(this.getStatuses());
    };

    for (const url of cfg.nostrRelays) {
      this.nostrWorkers.push(
        new NostrRelayWorker(url, cfg.nostrSubTopics, (d) => this.handleDelivery(d), handleStatus),
      );
    }
    for (const url of cfg.mqttBrokers) {
      this.mqttWorkers.push(
        new MqttBrokerWorker(url, cfg.mqttSubTopics, (d) => this.handleDelivery(d), handleStatus),
      );
    }
  }

  start(): void {
    for (const w of this.nostrWorkers) w.start();
    for (const w of this.mqttWorkers) w.start();
  }

  stop(): void {
    for (const w of this.nostrWorkers) w.stop();
    for (const w of this.mqttWorkers) w.stop();
  }

  getStatuses(): EndpointStatus[] {
    return [
      ...this.nostrWorkers.map((w) => w.getStatus()),
      ...this.mqttWorkers.map((w) => w.getStatus()),
    ];
  }

  private handleDelivery(d: Delivery): void {
    const isDup = this.dedupe.checkAndAdd(d.envelope.id, d.receivedAt);
    this.onArrival?.(d, isDup);
    if (!isDup) {
      this.onMessage(d);
    }
  }

  async publish(nostrTargetTopic: string, mqttTargetTopic: string, env: Envelope): Promise<number> {
    const json = JSON.stringify(env);
    const tasks: Promise<void>[] = [];

    if (nostrTargetTopic) {
      for (const w of this.nostrWorkers) {
        tasks.push(w.publish(nostrTargetTopic, json));
      }
    }
    if (mqttTargetTopic) {
      for (const w of this.mqttWorkers) {
        tasks.push(w.publish(mqttTargetTopic, json));
      }
    }

    const settled = await Promise.allSettled(tasks);
    const ok = settled.filter((r) => r.status === 'fulfilled').length;
    if (ok === 0) {
      throw new Error('no signaling transports accepted publish');
    }
    return ok;
  }
}
