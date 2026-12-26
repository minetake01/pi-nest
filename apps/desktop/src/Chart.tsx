import { For, Show, createSignal } from "solid-js";

const WIDTH = 324;
const HEIGHT = 64;

export type Series = { name: string; tone: "main" | "soft"; values: (number | null)[] };

/** "33分34秒"; tenths while they still matter. */
export function duration(ms: number): string {
  const seconds = ms / 1000;
  if (seconds < 10) return `${Math.round(seconds * 10) / 10}秒`;
  const whole = Math.round(seconds);
  if (whole < 60) return `${whole}秒`;
  if (whole < 3600) return `${Math.floor(whole / 60)}分${whole % 60}秒`;
  return `${Math.floor(whole / 3600)}時間${Math.floor((whole % 3600) / 60)}分`;
}

/**
 * Values over the running time, in equal parts of it. Bars stand on each other;
 * a line joins the parts that have a value.
 */
export default function Chart(props: {
  title: string;
  kind: "line" | "bars";
  series: Series[];
  runTime: number;
  changes: { at: number; model: string }[];
  format: (value: number) => string;
}) {
  const [hovered, setHovered] = createSignal<number | null>(null);
  const first = () => props.series[0].values;
  const count = () => first().length;
  const below = (index: number, until: number) =>
    props.series.slice(0, until).reduce((sum, series) => sum + (series.values[index] ?? 0), 0);
  const top = () => Math.max(...first().map((_, index) => below(index, props.series.length)));
  const x = (index: number) => ((index + 0.5) / count()) * WIDTH;
  const y = (value: number) => HEIGHT - (top() > 0 ? value / top() : 0) * (HEIGHT - 4);
  const points = (series: Series) =>
    series.values.flatMap((value, index) => (value === null ? [] : [{ x: x(index), y: y(value) }]));
  const bars = () =>
    props.series.flatMap((series, at) =>
      series.values.flatMap((value, index) => {
        if (value === null) return [];
        const from = below(index, at);
        return [{ tone: series.tone, x: x(index), y: y(from + value), height: y(from) - y(from + value) }];
      }),
    );
  /** The nearest part with a value: most parts of a short session have none. */
  const nearest = (offset: number) => {
    let found: number | null = null;
    first().forEach((value, index) => {
      if (value !== null && (found === null || Math.abs(x(index) - offset) < Math.abs(x(found) - offset))) found = index;
    });
    return found;
  };
  const reading = () => {
    const index = hovered();
    if (index === null || first()[index] === null) return `最大 ${props.format(top())}`;
    const values = props.series.map(
      (series) => `${props.series.length > 1 ? `${series.name} ` : ""}${props.format(series.values[index]!)}`,
    );
    return `${duration(((index + 0.5) / count()) * props.runTime)} · ${values.join(" / ")}`;
  };
  return (
    <figure class="chart">
      <figcaption>
        <span>{props.title}</span>
        <span class="reading">{reading()}</span>
      </figcaption>
      <svg
        width={WIDTH}
        height={HEIGHT}
        role="img"
        aria-label={`${props.title}、${reading()}`}
        onPointerMove={(e) => setHovered(nearest(e.clientX - e.currentTarget.getBoundingClientRect().left))}
        onPointerLeave={() => setHovered(null)}
      >
        <line class="base" x1="0" x2={WIDTH} y1={HEIGHT - 0.5} y2={HEIGHT - 0.5} />
        <Show
          when={props.kind === "line"}
          fallback={
            <For each={bars()}>
              {(bar) => (
                <rect class={bar.tone} x={bar.x - WIDTH / count() / 2 + 0.5} y={bar.y} width={WIDTH / count() - 1} height={bar.height} />
              )}
            </For>
          }
        >
          <For each={props.series}>
            {(series) => (
              <>
                <polyline class={series.tone} points={points(series).map((point) => `${point.x},${point.y}`).join(" ")} />
                {/* Few points are measurements; many are a course. */}
                <For each={points(series).length <= 12 ? points(series) : []}>
                  {(point) => <circle class={series.tone} cx={point.x} cy={point.y} r="2" />}
                </For>
              </>
            )}
          </For>
        </Show>
        <For each={props.changes}>
          {(change) => (
            <line class="change" x1={(change.at / props.runTime) * WIDTH} x2={(change.at / props.runTime) * WIDTH} y1="0" y2={HEIGHT} />
          )}
        </For>
        <Show when={hovered() !== null}>
          <line class="cursor" x1={x(hovered()!)} x2={x(hovered()!)} y1="0" y2={HEIGHT} />
        </Show>
      </svg>
      <Show when={props.series.length > 1}>
        <div class="legend">
          <For each={props.series}>
            {(series) => (
              <span>
                <i class={series.tone} />
                {series.name}
              </span>
            )}
          </For>
        </div>
      </Show>
    </figure>
  );
}
