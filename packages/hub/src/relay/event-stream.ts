import type { CanonicalEvent } from "@pi-nest/shared";
import type { EventStore } from "../db/interfaces.js";
import { SerialQueue } from "./writer-lock.js";

export type EventSink = (event: CanonicalEvent) => void | Promise<void>;
export type SubscriberErrorHandler = (
  error: unknown,
  sessionId: string,
  event: CanonicalEvent,
) => void;

interface Subscriber {
  sessionId: string;
  sink: EventSink;
  onError?: SubscriberErrorHandler;
}

const CATCH_UP_PAGE_SIZE = 500;

export class CanonicalEventStream {
  private readonly events: EventStore;
  private readonly queue = new SerialQueue();
  private readonly subscribers = new Map<string, Set<Subscriber>>();
  private readonly onSubscriberError: SubscriberErrorHandler | undefined;

  constructor(
    events: EventStore,
    onSubscriberError?: SubscriberErrorHandler,
  ) {
    this.events = events;
    this.onSubscriberError = onSubscriberError;
  }

  async append(event: CanonicalEvent): Promise<void> {
    await this.queue.run(async () => {
      await this.events.appendEvent(event);
      await this.deliver(event);
    });
  }

  async subscribe(
    sessionId: string,
    afterEventId: string | undefined,
    sink: EventSink,
    onError?: SubscriberErrorHandler,
  ): Promise<() => void> {
    return this.queue.run(async () => {
      let cursor = afterEventId;
      for (;;) {
        const page = await this.events.readEvents({
          session_id: sessionId,
          ...(cursor === undefined ? {} : { after_event_id: cursor }),
          limit: CATCH_UP_PAGE_SIZE,
        });
        if (page.length === 0) {
          break;
        }
        for (const event of page) {
          await sink(event);
        }
        if (page.length < CATCH_UP_PAGE_SIZE) {
          break;
        }
        cursor = page[page.length - 1]!.event_id;
      }

      const subscriber: Subscriber = {
        sessionId,
        sink,
        ...(onError === undefined ? {} : { onError }),
      };
      let subscribers = this.subscribers.get(sessionId);
      if (subscribers === undefined) {
        subscribers = new Set();
        this.subscribers.set(sessionId, subscribers);
      }
      subscribers.add(subscriber);

      return () => {
        const current = this.subscribers.get(sessionId);
        if (current === undefined) {
          return;
        }
        current.delete(subscriber);
        if (current.size === 0) {
          this.subscribers.delete(sessionId);
        }
      };
    });
  }

  subscriberCount(sessionId?: string): number {
    if (sessionId !== undefined) {
      return this.subscribers.get(sessionId)?.size ?? 0;
    }
    let total = 0;
    for (const subscribers of this.subscribers.values()) {
      total += subscribers.size;
    }
    return total;
  }

  private async deliver(event: CanonicalEvent): Promise<void> {
    const subscribers = this.subscribers.get(event.session_id);
    if (subscribers === undefined || subscribers.size === 0) {
      return;
    }

    await Promise.all(
      [...subscribers].map(async (subscriber) => {
        try {
          await subscriber.sink(event);
        } catch (error) {
          const current = this.subscribers.get(subscriber.sessionId);
          current?.delete(subscriber);
          if (current !== undefined && current.size === 0) {
            this.subscribers.delete(subscriber.sessionId);
          }
          subscriber.onError?.(error, subscriber.sessionId, event);
          this.onSubscriberError?.(error, subscriber.sessionId, event);
        }
      }),
    );
  }
}
