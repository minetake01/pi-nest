import { createSignal, onSettled } from "solid-js";
import { getCurrentWindow } from "@tauri-apps/api/window";
import { BrandMark, Icon } from "./design/icons";

/** The window's own top edge: it drags the window and holds its three buttons. */
export default function WindowBar(props: { onError: (cause: unknown) => void }) {
  const appWindow = getCurrentWindow();
  const [maximized, setMaximized] = createSignal(false);
  const run = (action: Promise<unknown>) => void action.catch((cause) => props.onError(cause));

  onSettled(() => {
    const read = () => run(appWindow.isMaximized().then(setMaximized));
    read();
    const listening = appWindow.onResized(read);
    run(listening);
    return () => run(listening.then((stop) => stop()));
  });

  return (
    <header class="window-bar" data-tauri-drag-region>
      <div class="brand">
        <BrandMark size={18} />
        <span>Pod Harness</span>
      </div>
      <div class="window-controls">
        <button aria-label="最小化" onClick={() => run(appWindow.minimize())}>
          <Icon name="minimize" />
        </button>
        <button aria-label={maximized() ? "元のサイズに戻す" : "最大化"} onClick={() => run(appWindow.toggleMaximize())}>
          <Icon name={maximized() ? "restore" : "maximize"} />
        </button>
        <button class="close" aria-label="ウィンドウを閉じる" onClick={() => run(appWindow.close())}>
          <Icon name="close" />
        </button>
      </div>
    </header>
  );
}
