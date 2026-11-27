import React from "react";
import ReactDOM from "react-dom/client";
import App from "./App";
import "./index.css";
import { markPlatform } from "./lib/platform";
import { trackInput } from "./lib/touch";

markPlatform();
trackInput();

ReactDOM.createRoot(document.getElementById("root")!).render(
  <React.StrictMode>
    <App />
  </React.StrictMode>
);
