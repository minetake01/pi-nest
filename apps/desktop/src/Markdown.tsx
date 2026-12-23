import { createEffect, createMemo } from "solid-js";
import markdownIt from "markdown-it";
import cjkFriendly from "markdown-it-cjk-friendly";
import { loadImage, type StoredImage } from "./hub";

// Not `html: true`: what a model writes must never become markup of this window.
const md = markdownIt({ html: false, linkify: true, breaks: true }).use(cjkFriendly);

// Not fuzzy: `README.md` and `main.rs` would pass for hosts under a country's domain.
md.linkify.set({ fuzzyLink: false, fuzzyEmail: false });

const onWeb = (url: string) => /^https?:\/\//i.test(url);

// Only what the system browser can open is a link. Anything else, a file path
// above all, stays as written instead of becoming a link that leads nowhere.
// An image may name a file, but the parser asks the same question for both.
let readingImage = false;
md.validateLink = (url) => readingImage || onWeb(url);
// Not found by its function's name: the build shortens those.
const rules = md.inline.ruler.getRules("");
md.inline.ruler.disable("image");
const parseImage = rules.find((rule) => !md.inline.ruler.getRules("").includes(rule))!;
md.inline.ruler.enable("image");
md.inline.ruler.at("image", (state, silent) => {
  readingImage = true;
  try {
    return parseImage(state, silent);
  } finally {
    readingImage = false;
  }
});

md.renderer.rules.image = (tokens, index, _options, env) => {
  const src = String(tokens[index].attrGet("src"));
  const label = md.utils.escapeHtml(tokens[index].content || src);
  const stored = (env as { images: StoredImage[] }).images.findIndex((image) => md.normalizeLink(image.name ?? "") === src);
  if (stored >= 0) return `<img data-image="${stored}" alt="${label}">`;
  if (!onWeb(src)) return `<span class="image-name" title="${md.utils.escapeHtml(src)}">${label}</span>`;
  // Not an <img>: fetching it would tell an outside server, unasked, whatever
  // the model put in the address.
  const around = tokens.slice(0, index).findLast((token) => token.type === "link_open" || token.type === "link_close");
  return around?.type === "link_open" ? label : `<a href="${md.utils.escapeHtml(src)}">${label}</a>`;
};

md.renderer.rules.table_open = () => '<div class="table-scroll"><table>';
md.renderer.rules.table_close = () => "</table></div>";

/** An agent's answer, laid out from the Markdown it is written in. */
export default function Markdown(props: {
  text: string;
  /** The files the answer shows, each named by the address its text gives. */
  images: StoredImage[];
  onOpenUrl: (url: string) => void;
}) {
  let root!: HTMLDivElement;
  const html = createMemo(() => md.render(props.text, { images: props.images }));
  createEffect(
    () => [html(), props.images] as const,
    ([, images]) => {
      for (const element of root.querySelectorAll<HTMLImageElement>("img[data-image]")) {
        void loadImage(element, images[Number(element.dataset.image)]);
      }
    },
  );
  // Followed in place, a link would replace the app with the page.
  const follow = (event: MouseEvent) => {
    const link = (event.target as Element).closest("a");
    if (!link) return;
    event.preventDefault();
    props.onOpenUrl(link.href);
  };
  return (
    <div
      ref={root}
      class="markdown"
      innerHTML={html()}
      onClick={follow}
      onAuxClick={(event) => {
        if (event.button === 1) follow(event);
      }}
    />
  );
}
