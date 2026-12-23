import { useEffect, useMemo, useState } from "react";
import { useTranslation } from "react-i18next";

import {
  getPublicShare,
  ShareNotFoundError,
  type Message,
  type PublicShare,
  type PublicShareMessage,
} from "../api";
import { withNormalizedBlocks } from "../chat/contentBlocks";
import { MessageBubble } from "../chat/messages";
import loomLogo from "../assets/loom-logo.svg";

type Status = "loading" | "not-found" | "error" | "ready";

// SharePage is the standalone, read-only public viewer. It is mounted directly by
// main.tsx (outside <App/>) so a logged-out visitor never hits the auth gate. It
// renders only the frozen snapshot: title, "Shared by", a notice, and the
// transcript — no sidebar, composer, actions, metrics, or citations.
export function SharePage({ shareId }: { shareId: string }) {
  const { t } = useTranslation();
  const [status, setStatus] = useState<Status>("loading");
  const [share, setShare] = useState<PublicShare | null>(null);

  useEffect(() => {
    // Defense in depth alongside the X-Robots-Tag header: keep crawlers out.
    const meta = document.createElement("meta");
    meta.name = "robots";
    meta.content = "noindex, nofollow";
    document.head.appendChild(meta);
    return () => {
      document.head.removeChild(meta);
    };
  }, []);

  useEffect(() => {
    let active = true;
    // eslint-disable-next-line react-hooks/set-state-in-effect -- back to loading before the fetch
    setStatus("loading");
    getPublicShare(shareId)
      .then((loaded) => {
        if (!active) return;
        setShare(loaded);
        setStatus("ready");
        if (loaded.title !== "") document.title = `${loaded.title} · Loom`;
      })
      .catch((err) => {
        if (!active) return;
        setStatus(err instanceof ShareNotFoundError ? "not-found" : "error");
      });
    return () => {
      active = false;
    };
  }, [shareId]);

  // Adapted once per snapshot, not per render: the bubbles are memoized on the
  // message object.
  const messages = useMemo(
    () => share?.messages.map(toRenderMessage) ?? [],
    [share],
  );

  if (status === "loading") {
    return <CenteredNotice>{t("share.loading")}</CenteredNotice>;
  }
  if (status === "not-found") {
    return <CenteredNotice>{t("share.notAvailable")}</CenteredNotice>;
  }
  if (status === "error" || share === null) {
    return <CenteredNotice>{t("share.loadError")}</CenteredNotice>;
  }

  return (
    <main className="flex min-h-svh flex-col bg-bg font-sans text-ink">
      <header className="flex shrink-0 items-center justify-between gap-3 border-b border-[#252523] px-4 py-3 sm:px-6">
        <div className="flex min-w-0 items-center gap-2">
          <img src={loomLogo} alt="" aria-hidden className="h-5 w-5 shrink-0" />
          <h1 className="min-w-0 truncate font-sans text-sm font-normal text-[#d5d2c9]">
            {share.title || t("share.sharedConversation")}
          </h1>
        </div>
        {share.author !== "" && (
          <span className="shrink-0 rounded-md bg-[#46453f] px-2.5 py-0.5 text-sm text-[#d6d3ca]">
            {t("share.sharedBy", { author: share.author })}
          </span>
        )}
      </header>

      <div className="ui-transcript flex-1 overflow-y-auto px-4 pt-8 [scrollbar-gutter:stable_both-edges] md:px-8">
        <div className="ui-thread-rail mx-auto w-full max-w-[720px] space-y-6 pb-16">
          <ShareNotice />
          {messages.map((message) => (
            <div key={message.id} className="space-y-6">
              <MessageBubble message={message} retryMessage={null} publicView />
            </div>
          ))}
        </div>
      </div>
    </main>
  );
}

// ShareNotice is the thin info banner above the transcript. It mirrors Claude's
// notice but drops the "Report" affordance and the vendor framing.
function ShareNotice() {
  const { t } = useTranslation();
  return (
    <div className="flex items-start gap-2 rounded-lg border border-[#34342f] bg-[#262622] px-4 py-3 text-[13px] leading-relaxed text-[#9a958b]">
      <span aria-hidden className="mt-px text-[#7f7b72]">
        ⓘ
      </span>
      <p>{t("share.notice")}</p>
    </div>
  );
}

function CenteredNotice({ children }: { children: React.ReactNode }) {
  return (
    <main className="flex min-h-svh items-center justify-center bg-bg px-6 text-center font-sans text-muted">
      <div className="flex max-w-md flex-col items-center gap-4">
        <img src={loomLogo} alt="" aria-hidden className="h-10 w-10" />
        <p>{children}</p>
      </div>
    </main>
  );
}

// toRenderMessage adapts a sanitized snapshot message to the shape MessageBubble
// renders. Fields the public snapshot omits (attachments, tokens) are simply absent;
// publicView mode never reads them.
//
// citations carry through when present: they are the web sources the backend allowed
// out, and they are what turns the [n] markers in the prose into links to the pages
// they cite. publicView still skips MessageCitations, so a share gets linked markers
// and no drawer.
function toRenderMessage(
  message: PublicShareMessage,
): Message & { hadAttachment?: boolean } {
  return withNormalizedBlocks({
    id: message.id,
    threadId: "",
    role: message.role,
    content: message.content,
    artifacts: message.artifacts,
    contentBlocks: message.contentBlocks,
    citations: message.citations,
    createdAt: message.createdAt,
    hadAttachment: message.hadAttachment,
  });
}
