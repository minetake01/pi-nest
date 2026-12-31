import { For, Show, createMemo, createSignal } from "solid-js";

export type Series = {
  name: string;
  tone: "main" | "soft" | "third";
  values: (number | null)[];
  /** A line runs along the values; an area is filled down to what lies beneath it. */
  shape: "line" | "area";
  /**
   * Scales this series to the top on its own, so that unlike units share one
   * chart. The others then share the scale of the largest of them.
   */
  own?: boolean;
};

/** "33分34秒"; tenths while they still matter. */
export function duration(ms: number): string {
  const seconds = ms / 1000;
  if (seconds < 10) return `${Math.round(seconds * 10) / 10}秒`;
  const whole = Math.round(seconds);
  if (whole < 60) return `${whole}秒`;
  if (whole < 3600) return `${Math.floor(whole / 60)}分${whole % 60}秒`;
  return `${Math.floor(whole / 3600)}時間${Math.floor((whole % 3600) / 60)}分`;
}

type Point = { x: number; y: number };

/** A course from point to point in straight pieces. */
function polyline(points: Point[]): string {
  if (points.length === 0) return "";
  return `M${points[0].x},${points[0].y} ${points.slice(1).map((point) => `L${point.x},${point.y}`).join(" ")}`;
}

/**
 * Values over the steps of a session, one step to an equal width. Areas stand
 * on the areas after them and are filled down to them, so the series name a
 * pile from its top down; a line runs straight from step to step that has a
 * value. A step without one is not drawn: a shape goes on to the next step that
 * has one.
 */
export default function Chart(props: {
  /** What the chart measures. */
  title: string;
  /**
   * The values to show, one string per line, for the hovered step or for the
   * whole chart when there is none. Without it each series is named in turn.
   */
  readout?: (index: number | null) => string[];
  series: Series[];
  /** How tall the drawing is, without its caption and legend. */
  height?: number;
  changes: { step: number; model: string }[];
  /** Formats a value the way its series is measured. */
  format: (value: number, series: Series) => string;
}) {
  const WIDTH = 324;
  const INSET = 2;
  const [hovered, setHovered] = createSignal<number | null>(null);
  /**
   * One reading of the series for a whole render. A prop is read again every
   * time it is asked for, and its list and objects would then be new ones: a
   * layer could not be found among the series it came from.
   */
  const list = createMemo(() => props.series);
  const count = () => list()[0].values.length;
  /** The areas that come after one, whose heights it stands on. */
  const beneath = (series: Series) => list().slice(list().indexOf(series) + 1).filter((item) => item.shape === "area");
  const valueOf = (series: Series, index: number) => series.values[index] ?? 0;
  /** How high the top of a series is: its own value over the areas beneath it. */
  const height = (series: Series, index: number) =>
    valueOf(series, index) + beneath(series).reduce((sum, item) => sum + valueOf(item, index), 0);
  /** The largest a series reaches: a line its own values, an area the pile it is part of. */
  const crest = (series: Series) => {
    let most = 0;
    series.values.forEach((value, index) => {
      if (value !== null) most = Math.max(most, series.shape === "area" ? height(series, index) : value);
    });
    return most;
  };
  /** The largest of a series' own values, without what it stands on. */
  const peak = (series: Series) => {
    let most = 0;
    for (const value of series.values) if (value !== null) most = Math.max(most, value);
    return most;
  };
  const scaleOf = (series: Series) => {
    if (series.own) return crest(series);
    // Series of one measure share the largest pile among them.
    const shared = list().filter((item) => !item.own);
    return shared.reduce((most, item) => Math.max(most, crest(item)), 0);
  };
  const size = () => props.height ?? 64;
  const x = (index: number) => ((index + 0.5) / count()) * WIDTH;
  const y = (series: Series, value: number) => {
    const scale = scaleOf(series) || 1;
    const room = size() - 2 * INSET;
    return size() - INSET - Math.min(1, value / scale) * room;
  };
  /** Where an edge of a series lies, over the steps that have a value. */
  const edge = (series: Series, lift: (index: number) => number) =>
    series.values.flatMap((_, index): Point[] =>
      series.values[index] === null ? [] : [{ x: x(index), y: y(series, lift(index)) }],
    );
  /**
   * One layer of a pile. Its outline runs along its own top, drops to the top
   * of the layers beneath it, and returns along that.
   */
  const areaPath = (series: Series) => {
    const rise = (index: number) => beneath(series).reduce((sum, item) => sum + valueOf(item, index), 0);
    const upper = edge(series, (index) => rise(index) + valueOf(series, index));
    const lower = edge(series, rise).reverse();
    if (upper.length === 0 || lower.length === 0) return "";
    return [polyline(upper), ...lower.map((point) => `L${point.x},${point.y}`), "Z"].join(" ");
  };
  const linePath = (series: Series) =>
    polyline(series.values.flatMap((value, index): Point[] => (value === null ? [] : [{ x: x(index), y: y(series, value) }])));
  /** The nearest step with a value: a step without one is not drawn. */
  const nearest = (offset: number) => {
    let found: number | null = null;
    list()[0].values.forEach((value, index) => {
      if (value !== null && (found === null || Math.abs(x(index) - offset) < Math.abs(x(found) - offset))) found = index;
    });
    return found;
  };
  const lines = () => {
    const index = hovered();
    const step = index === null || list()[0].values[index] === null ? null : index;
    if (props.readout) return props.readout(step);
    const labels = list().map((series) => {
      const shown = step === null ? undefined : series.values[step];
      const label = props.format(shown ?? peak(series), series);
      if (list().length > 1) return `${series.name} ${label}`;
      return shown == null ? `最大 ${label}` : label;
    });
    return [labels.join(" / ")];
  };
  return (
    <figure class="chart">
      <figcaption>
        <span>{props.title}</span>
        <span class="reading">
          <For each={lines()}>{(line) => <span class="line">{line}</span>}</For>
        </span>
      </figcaption>
      <svg
        width={WIDTH}
        height={size()}
        role="img"
        aria-label={`${props.title}、${lines().join("、")}`}
        onPointerMove={(e) => setHovered(nearest(e.clientX - e.currentTarget.getBoundingClientRect().left))}
        onPointerLeave={() => setHovered(null)}
      >
        {/* From the bottom of the pile up, so that a thin layer is not covered by the edge of the one beneath it. */}
        <For each={list().filter((series) => series.shape === "area").reverse()}>
          {(series) => <path class={`${series.tone} area`} d={areaPath(series)} />}
        </For>
        <For each={list().filter((series) => series.shape === "line")}>
          {(series) => <path class={`${series.tone} line`} d={linePath(series)} />}
        </For>
        <line class="base" x1="0" x2={WIDTH} y1={size() - 0.5} y2={size() - 0.5} />
        <For each={props.changes}>
          {(change) => (
            <line class="change" x1={(change.step / count()) * WIDTH} x2={(change.step / count()) * WIDTH} y1="0" y2={size()} />
          )}
        </For>
        <Show when={hovered() !== null}>
          <line class="cursor" x1={x(hovered()!)} x2={x(hovered()!)} y1="0" y2={size()} />
        </Show>
      </svg>
      <Show when={list().length > 1}>
        <div class="legend">
          <For each={list()}>
            {(series) => (
              <span>
                <i class={`${series.tone} ${series.shape}`} />
                {series.name}
              </span>
            )}
          </For>
        </div>
      </Show>
    </figure>
  );
}
