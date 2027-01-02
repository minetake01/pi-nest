import { Show, createSignal } from "solid-js";
import { Icon } from "./design/icons";

const [shown, setShown] = createSignal<{ src: string; alt: string; opener: HTMLElement } | null>(null);

/** Shows the image of a pressed `.image-btn` over the page. One that did not load has nothing to show. */
export function enlarge(opener: HTMLElement) {
  const image = opener.querySelector("img");
  if (image?.src) setShown({ src: image.src, alt: image.alt, opener });
}

export const closeImage = () => setShown(null);

/** The image that was pressed, as large as the window lets it be. */
export default function ImageViewer() {
  return (
    <Show when={shown()} keyed>
      {(image) => {
        const close = () => {
          closeImage();
          image.opener.focus({ preventScroll: true });
        };
        return (
          <div
            class="scrim image-viewer"
            role="dialog"
            aria-modal="true"
            aria-label={image.alt}
            onClick={close}
            onKeyDown={(e) => {
              if (e.key === "Escape") close();
              // There is one button, and the page behind is out of reach.
              if (e.key === "Tab") e.preventDefault();
            }}
          >
            <img src={image.src} alt={image.alt} />
            {/* Its press is one on the viewer, which closes wherever it is pressed. */}
            <button class="icon-btn" aria-label="閉じる" ref={(element) => queueMicrotask(() => element.focus())}>
              <Icon name="close" />
            </button>
          </div>
        );
      }}
    </Show>
  );
}
