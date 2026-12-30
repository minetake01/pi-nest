import { For, Show, createEffect, createMemo, createSignal } from "solid-js";
import {
  BAR_WIDTH,
  GROUP_NAMES,
  barLayout,
  itemKey,
  itemName,
  itemShade,
  shareOf,
  shownParts,
  spread,
  tokenCount,
  usedPercent,
  type ContextUsage,
  type UsageGroup,
  type UsageItem,
} from "./contextUsage";
import { Note } from "./design/components";
import { Disclosure, Icon } from "./design/icons";
import { rpc } from "./hub";

/** Set while the parts are shown as shares of the window. */
const AS_SHARES = "pinest.contextShares";

const present = <T extends { tokens: number }>(parts: T[]) => parts.filter((part) => part.tokens > 0);

/** With what the part belongs to, a share is also given of that. */
type Amount = (tokens: number, whole?: number) => string;

/** One line of a group. The results of tools open into the tools. */
function Item(props: { item: UsageItem; shade: number; group: number; amount: Amount; onPoint: (item: string) => void }) {
  const point = () => props.onPoint(itemKey(props.item));
  const leave = () => props.onPoint("");
  const parts = () => shownParts(props.item);
  const line = () => (
    <>
      <i class={`shade-${props.shade}`} />
      <span>{itemName(props.item)}</span>
    </>
  );
  return (
    <Show
      when={parts().length > 0}
      fallback={
        <div class="context-line" title={props.item.name} onPointerEnter={point} onPointerLeave={leave}>
          {line()}
          <b>{props.amount(props.item.tokens, props.group)}</b>
        </div>
      }
    >
      <details onPointerEnter={point} onPointerLeave={leave}>
        <summary class="context-line">
          {line()}
          <Disclosure />
          <b>{props.amount(props.item.tokens, props.group)}</b>
        </summary>
        <For each={parts()} keyed={itemKey}>
          {(part) => (
            <div class="context-line part">
              <span>{itemName(part())}</span>
              <b>{props.amount(part().tokens, props.item.tokens)}</b>
            </div>
          )}
        </For>
      </details>
    </Show>
  );
}

/** A group, and what is in it once it is opened. */
function Group(props: {
  group: UsageGroup;
  /** Whether its items are told apart by colour. */
  told: boolean;
  open: boolean;
  amount: Amount;
  onPoint: (kind: string) => void;
  onPointItem: (item: string) => void;
  onToggle: () => void;
}) {
  const items = () => present(props.group.items);
  const line = () => (
    <>
      <i />
      <span>{GROUP_NAMES[props.group.kind] ?? props.group.kind}</span>
    </>
  );
  return (
    <div
      class={`${props.group.kind}${props.told ? " told" : ""}`}
      onPointerEnter={() => props.onPoint(props.group.kind)}
      onPointerLeave={() => props.onPoint("")}
    >
      <Show
        when={items().length > 0}
        fallback={
          <div class="context-line">
            {line()}
            <b>{props.amount(props.group.tokens)}</b>
          </div>
        }
      >
        <details open={props.open}>
          <summary
            class="context-line"
            onClick={(e) => {
              // The bar opens in the same moment, so both follow one state.
              e.preventDefault();
              props.onToggle();
            }}
          >
            {line()}
            <Disclosure />
            <b>{props.amount(props.group.tokens)}</b>
          </summary>
          <div class="context-items">
            <For each={items()} keyed={itemKey}>
              {(item) => (
                <Item
                  item={item()}
                  shade={itemShade(items(), item())}
                  group={props.group.tokens}
                  amount={props.amount}
                  onPoint={props.onPointItem}
                />
              )}
            </For>
          </div>
        </details>
      </Show>
    </div>
  );
}

/** The window as a line. It zooms in on an opened group. */
function Bar(props: {
  usage: ContextUsage;
  told: string;
  open: string;
  pointedItem: string;
  amount: Amount;
  onPoint: (kind: string) => void;
  onPointItem: (item: string) => void;
}) {
  const layout = createMemo(() => barLayout(props.usage, props.open));
  return (
    <div class={`context-bar${props.open ? " zoomed" : ""}`} style={{ width: `${BAR_WIDTH}px` }}>
      <For each={present(props.usage.groups)} keyed={(group) => group.kind}>
        {(group) => {
          const items = () => present(group().items);
          const widths = createMemo(() => spread(items().map((item) => item.tokens), BAR_WIDTH, 2));
          const told = () => props.told === group().kind;
          const place = () => layout()[group().kind];
          return (
            <div
              class={`${group().kind}${told() ? " told" : ""}`}
              style={{ transform: `translateX(${place().start}px) scaleX(${place().width / BAR_WIDTH})` }}
              onPointerEnter={() => props.onPoint(group().kind)}
              onPointerLeave={() => props.onPoint("")}
            >
              <For each={items()} keyed={itemKey} fallback={<i style={{ "flex-grow": 1 }} />}>
                {(item, index) => (
                  <i
                    class={`shade-${itemShade(items(), item())}${told() && props.pointedItem && props.pointedItem !== itemKey(item()) ? " faded" : ""}`}
                    style={{ "flex-grow": widths()[index()] }}
                    title={`${itemName(item())} ${props.amount(item().tokens, group().tokens)}`}
                    onPointerEnter={() => props.onPointItem(itemKey(item()))}
                    onPointerLeave={() => props.onPointItem("")}
                  />
                )}
              </For>
            </div>
          );
        }}
      </For>
    </div>
  );
}
/** A circle that fills with the context. */
function Ring(props: { percent: number }) {
  return (
    <svg class="ring" width="14" height="14" viewBox="0 0 14 14" aria-hidden="true">
      <circle cx="7" cy="7" r="5.5" />
      <Show when={props.percent > 0}>
        <circle class="used" cx="7" cy="7" r="5.5" pathLength="100" stroke-dasharray={`${Math.min(100, props.percent)} 100`} />
      </Show>
    </svg>
  );
}

/** How much of what the model can take is in use, and by what. */
export default function ContextStat(props: {
  sessionId: string;
  online: boolean;
  /** Changes whenever the context or the model may have. */
  progress: string;
}) {
  const [usage, setUsage] = createSignal<ContextUsage | null>(null);
  const [problem, setProblem] = createSignal("");
  const [pointed, setPointed] = createSignal("");
  const [pointedItem, setPointedItem] = createSignal("");
  const [chosen, setChosen] = createSignal("");
  /** The one open group; none when what was opened is gone. */
  const open = () => {
    const group = usage()?.groups.find((item) => item.kind === chosen());
    return group && present(group.items).length > 0 ? group.kind : "";
  };
  /** The group whose items are told apart by colour. */
  const told = () => open() || pointed();
  const [asShares, setAsShares] = createSignal(localStorage.getItem(AS_SHARES) !== null);
  const target = () => (props.online ? props.sessionId : "");
  let latest = 0;

  async function read(sessionId: string) {
    const reading = ++latest;
    try {
      const result = await rpc<ContextUsage>("sessions.context_usage", { session_id: sessionId });
      if (reading !== latest) return;
      setUsage(result);
      setProblem("");
    } catch (cause) {
      if (reading !== latest) return;
      setUsage(null);
      setProblem(cause instanceof Error ? cause.message : String(cause));
    }
  }
  createEffect(target, (sessionId) => {
    latest += 1;
    setUsage(null);
    setChosen("");
    setProblem(sessionId ? "" : "この会話のノードがオフラインです");
  });
  createEffect(
    () => [target(), props.progress] as const,
    ([sessionId]) => {
      if (sessionId) void read(sessionId);
    },
  );

  function toggleShares() {
    const next = !asShares();
    setAsShares(next);
    if (next) localStorage.setItem(AS_SHARES, "1");
    else localStorage.removeItem(AS_SHARES);
  }
  const amount: Amount = (tokens, whole) => {
    const current = usage();
    if (!asShares() || !current || current.window <= 0) return `~${tokenCount(tokens)}`;
    const share = shareOf(current.window, tokens);
    return whole === undefined ? share : `${share} (${shareOf(whole, tokens)})`;
  };

  const percent = () => {
    const current = usage();
    return current && usedPercent(current);
  };
  const label = () => {
    const current = usage();
    if (!current) return problem() ? "不明" : "…";
    return percent() === null ? `~${tokenCount(current.tokens)}` : `${percent()}%`;
  };
  return (
    <>
      <button class="stat" popovertarget="stat-context" title="コンテキストの使用量" aria-label={`コンテキストの使用量 ${label()}`}>
        <Ring percent={percent() ?? 0} />
        {label()}
      </button>
      <section id="stat-context" class="stat-panel context-usage" popover="auto" aria-label="コンテキストの使用量">
        <Show
          when={usage()}
          fallback={<Note>{problem() ? `コンテキストの使用量を取得できません: ${problem()}` : "コンテキストの使用量を調べています"}</Note>}
        >
          {(current) => (
            <>
              <div class="context-total">
                <Show when={percent() !== null} fallback={<span>コンテキストの使用量</span>}>
                  <span>
                    コンテキストの <b>{percent()}%</b> を使用中
                  </span>
                </Show>
                <b>
                  ~{tokenCount(current().tokens)}
                  {current().window > 0 ? ` / ${tokenCount(current().window)}` : ""}
                </b>
                <Show when={current().window > 0}>
                  <button
                    class="icon-btn"
                    aria-label="内訳を % で表示"
                    aria-pressed={asShares() ? "true" : "false"}
                    title={asShares() ? "内訳をトークン数で表示" : "内訳を % で表示（コンテキスト長に対する割合。括弧内は 1 つ上の分類の中での割合）"}
                    onClick={toggleShares}
                  >
                    <Icon name="percent" size={14} />
                  </button>
                </Show>
              </div>
              <Show when={current().window > 0} fallback={<Note>このモデルのコンテキスト長は分かりません</Note>}>
                <Bar
                  usage={current()}
                  told={told()}
                  open={open()}
                  pointedItem={pointedItem()}
                  amount={amount}
                  onPoint={setPointed}
                  onPointItem={setPointedItem}
                />
              </Show>
              <div class="context-parts">
                <For each={present(current().groups)} keyed={(group) => group.kind}>
                  {(group) => (
                    <Group
                      group={group()}
                      told={told() === group().kind}
                      open={open() === group().kind}
                      amount={amount}
                      onPoint={setPointed}
                      onPointItem={setPointedItem}
                      onToggle={() => setChosen(open() === group().kind ? "" : group().kind)}
                    />
                  )}
                </For>
              </div>
            </>
          )}
        </Show>
      </section>
    </>
  );
}
