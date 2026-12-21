/* @refresh reload */
import { render } from "@solidjs/web";
import App from "./App";
import "./design/tokens.css";
import "./design/components.css";
import "./styles.css";
import "./settings.css";

render(() => <App />, document.getElementById("root")!);
