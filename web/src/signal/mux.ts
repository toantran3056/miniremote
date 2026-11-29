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

interface PendingPublish {
  nostrTargetTopic: string;
  mqttTargetTopic: string;
  env: Envelope;
  resolve: (n: number) => void;
  reject: (err: Error) => void;
  timer: ReturnType<typeof setTimeout>;
}

export class SignalMultiplexer {
  private readonly nostrWorkers: NostrRelayWorker[] = [];
  private readonly mqttWorkers: MqttBrokerWorker[] = [];
  private readonly dedupe = new ReplayCache();
  private readonly onMessage: (d: Delivery) => void;
  private readonly onArrival?: (d: Delivery, isDuplicate: boolean) => void;
  private readonly onStatusChange?: (statuses: EndpointStatus[]) => void;
  private readonly pendingQueue: PendingPublish[] = [];

  constructor(cfg: MuxConfig) {
    this.onMessage = cfg.onMessage;
    this.onArrival = cfg.onArrival;
    this.onStatusChange = cfg.onStatusChange;

    const handleStatus = () => {
      const sts = this.getStatuses();
      if (sts.some((s) => s.state === 'connected')) {
        this.flushPending();
      }
      this.onStatusChange?.(sts);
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
    while (this.pendingQueue.length > 0) {
      const item = this.pendingQueue.shift()!;
      clearTimeout(item.timer);
      item.reject(new Error('signaling stopped'));
    }
    for (const w of this.nostrWorkers) w.stop();
    for (const w of this.mqttWorkers) w.stop();
  }

  getStatuses(): EndpointStatus[] {
    return [
      ...this.nostrWorkers.map((w) => w.getStatus()),
      ...this.mqttWorkers.map((w) => w.getStatus()),
    ];
  }

  private hasConnectedTransport(): boolean {
    return this.getStatuses().some((s) => s.state === 'connected');
  }

  private flushPending(): void {
    while (this.pendingQueue.length > 0 && this.hasConnectedTransport()) {
      const item = this.pendingQueue.shift()!;
      clearTimeout(item.timer);
      this.publishNow(item.nostrTargetTopic, item.mqttTargetTopic, item.env).then(
        item.resolve,
        item.reject,
      );
    }
  }

  private handleDelivery(d: Delivery): void {
    const isDup = this.dedupe.checkAndAdd(d.envelope.id, d.receivedAt);
    this.onArrival?.(d, isDup);
    if (!isDup) {
      this.onMessage(d);
    }
  }

  async publish(nostrTargetTopic: string, mqttTargetTopic: string, env: Envelope): Promise<number> {
    if (!this.hasConnectedTransport()) {
      return new Promise<number>((resolve, reject) => {
        const timer = setTimeout(() => {
          const idx = this.pendingQueue.findIndex((p) => p.timer === timer);
          if (idx >= 0) this.pendingQueue.splice(idx, 1);
          reject(new Error('hết thời gian chờ kết nối relay/broker (10s)'));
        }, 10_000);
        this.pendingQueue.push({ nostrTargetTopic, mqttTargetTopic, env, resolve, reject, timer });
      });
    }
    return this.publishNow(nostrTargetTopic, mqttTargetTopic, env);
  }

  private async publishNow(nostrTargetTopic: string, mqttTargetTopic: string, env: Envelope): Promise<number> {
    const json = JSON.stringify(env);
    const tasks: Promise<void>[] = [];

    if (nostrTargetTopic) {
      for (const w of this.nostrWorkers) {
        if (w.getStatus().state === 'connected') {
          tasks.push(w.publish(nostrTargetTopic, json));
        }
      }
    }
    if (mqttTargetTopic) {
      for (const w of this.mqttWorkers) {
        if (w.getStatus().state === 'connected') {
          tasks.push(w.publish(mqttTargetTopic, json));
        }
      }
    }

    if (tasks.length === 0) {
      throw new Error('chưa có transport signaling nào đang kết nối');
    }

    const settled = await Promise.allSettled(tasks);
    const ok = settled.filter((r) => r.status === 'fulfilled').length;
    if (ok === 0) {
      throw new Error('không transport nào chấp nhận gửi bản tin');
    }
    return ok;
  }
}
