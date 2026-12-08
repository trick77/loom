import React, { Suspense, lazy } from "react";
import ReactDOM from "react-dom/client";
import App from "./App";
// Loaded only on a share URL: a visitor with a link should not download the
// app shell to read one transcript.
const SharePage = lazy(() =>
  import("./share/SharePage").then((module) => ({ default: module.SharePage })),
);
import "./i18n";
import "./index.css";
import { settleEnterAnimations } from "./settleEnter";

settleEnterAnimations();
const root = ReactDOM.createRoot(document.getElementById("root")!);

// Public share viewer: handled BEFORE <App/> so it never runs the auth gate
// (App calls getMe and redirects to sign-in). A logged-out visitor with a share
// link must reach a standalone, read-only page with no app shell.
const sharePath = "/share/";
if (window.location.pathname.startsWith(sharePath)) {
  const shareId = decodeURIComponent(
    window.location.pathname.slice(sharePath.length),
  );
  root.render(
    <React.StrictMode>
      <Suspense fallback={null}>
        <SharePage shareId={shareId} />
      </Suspense>
    </React.StrictMode>,
  );
} else {
  root.render(
    <React.StrictMode>
      <App />
    </React.StrictMode>,
  );
}
