import { useEffect, useState } from "react";
import { useTranslation } from "react-i18next";

import { createShare, disableShare, updateShare, type ShareInfo } from "../api";
import { Icon, type IconName } from "../chat/Icon";
import { useEscapeKey } from "../chat/useEscapeKey";
import { useCopyFeedback } from "../useCopyFeedback";

// ShareDialog is the owner-facing share modal. It copies Claude's flow 1:1, minus
// "Share with your team" and minus "Report": Keep private ⇄ Create public link,
// with an Update affordance when the thread has new messages since the snapshot.
export function ShareDialog({
  threadId,
  share,
  hasNewMessages,
  onShareChange,
  onClose,
}: {
  threadId: string;
  share: ShareInfo | null;
  /** True when the thread has messages newer than the current snapshot. */
  hasNewMessages: boolean;
  onShareChange(next: ShareInfo | null): void;
  onClose(): void;
}) {
  const { t } = useTranslation();
  const isShared = share?.shared === true;
  const [choice, setChoice] = useState<"private" | "public">(
    isShared ? "public" : "private",
  );
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<string | null>(null);
  const { status: copyStatus, copy } = useCopyFeedback(1500);
  const copied = copyStatus === "copied";

  useEffect(() => {
    // eslint-disable-next-line react-hooks/set-state-in-effect -- re-seeded whenever the share arrives
    setChoice(share?.shared === true ? "public" : "private");
  }, [share]);

  // Close on Escape, matching the app's other dismissible surfaces.
  useEscapeKey(onClose);

  async function run<T>(fn: () => Promise<T>, after?: (result: T) => void) {
    setBusy(true);
    setError(null);
    try {
      const result = await fn();
      after?.(result);
    } catch {
      setError(t("share.error"));
    } finally {
      setBusy(false);
    }
  }

  function selectPrivate() {
    if (busy) return;
    if (isShared) {
      void run(
        () => disableShare(threadId),
        () => onShareChange(share ? { ...share, shared: false } : null),
      );
    }
    setChoice("private");
  }

  function selectPublic() {
    if (busy) return;
    setChoice("public");
    if (!isShared) {
      void run(
        () => createShare(threadId),
        (info) => onShareChange(info),
      );
    }
  }

  const absoluteUrl =
    share && !share.shareUrl.startsWith("http")
      ? window.location.origin + share.shareUrl
      : (share?.shareUrl ?? "");

  async function copyLink() {
    if (!absoluteUrl) return;
    if (!(await copy(absoluteUrl))) setError(t("share.copyFailed"));
  }

  return (
    <div
      className="fixed inset-0 z-50 flex items-center justify-center bg-[rgba(0,0,0,0.5)] px-4 backdrop-blur-[2px] ui-scrim-in"
      role="dialog"
      aria-modal="true"
      aria-label={isShared ? t("share.chatShared") : t("share.shareChat")}
      onMouseDown={(event) => {
        if (event.target === event.currentTarget) onClose();
      }}
    >
      <div className="w-full max-w-[528px] rounded-[14px] border border-[#454540] bg-[#363632] p-5 text-[#f4f0e8] shadow-[0_24px_48px_rgba(0,0,0,0.45)] ui-dialog-in">
        <div className="flex items-start justify-between gap-3">
          <div className="min-w-0">
            <h2 className="font-sans text-[22px] font-semibold text-[#f4f0e8]">
              {isShared ? t("share.chatShared") : t("share.shareChat")}
            </h2>
            <p className="mt-0.5 text-sm text-[#a8a399]">
              {isShared ? (
                hasNewMessages ? (
                  <>
                    {t("share.newMessages")}{" "}
                    <button
                      type="button"
                      className="font-medium text-[#5599e7] underline underline-offset-2 transition-colors hover:text-[#6da7ec] disabled:opacity-50"
                      disabled={busy}
                      onClick={() =>
                        void run(
                          () => updateShare(threadId),
                          (info) => onShareChange(info),
                        )
                      }
                    >
                      {t("share.update")}
                    </button>
                  </>
                ) : (
                  t("share.futureNotIncluded")
                )
              ) : (
                t("share.onlyUpToNow")
              )}
            </p>
          </div>
          <button
            type="button"
            aria-label={t("common.close")}
            className="shrink-0 leading-none text-[#d5d2c9] transition-colors hover:text-white"
            onClick={onClose}
          >
            <Icon name="close" size="1.25rem" />
          </button>
        </div>

        {/* Options sit inside one rounded frame with dividers, matching the reference. */}
        <div className="mt-4 overflow-hidden rounded-xl border border-[#454540] divide-y divide-[#454540]">
          <ShareOption
            icon="lock"
            title={t("share.keepPrivate")}
            subtitle={t("share.keepPrivateSub")}
            selected={choice === "private"}
            disabled={busy}
            onClick={selectPrivate}
          />
          <ShareOption
            icon="globe"
            title={t("share.createPublicLink")}
            subtitle={t("share.createPublicLinkSub")}
            selected={choice === "public"}
            disabled={busy}
            onClick={selectPublic}
          />
        </div>

        {isShared && choice === "public" && (
          <div className="mt-4 flex items-center gap-1 rounded-lg border border-[#454540] bg-[#2a2a28] py-1 pl-3 pr-1">
            {/* The URL fades out on the right (mask) so it never runs under the button. */}
            <span
              title={absoluteUrl}
              className="min-w-0 flex-1 overflow-hidden whitespace-nowrap text-sm text-[#cfcbc1]"
              style={{
                WebkitMaskImage:
                  "linear-gradient(to right, #000 calc(100% - 28px), transparent)",
                maskImage:
                  "linear-gradient(to right, #000 calc(100% - 28px), transparent)",
              }}
            >
              {absoluteUrl}
            </span>
            <button
              type="button"
              className="shrink-0 rounded-md bg-[#f4f0e8] px-3 py-1.5 text-sm font-medium text-[#1c1c19] transition-colors hover:bg-white disabled:opacity-50"
              disabled={busy}
              onClick={() => void copyLink()}
            >
              {copied ? (
                <span className="ui-swap-in">{t("share.copied")}</span>
              ) : (
                t("share.copyLink")
              )}
            </button>
          </div>
        )}

        {/* Disclaimer — Claude's wording minus the Usage Policy link (loom has none). */}
        <p className="mt-4 text-xs leading-relaxed text-[#8a857b]">
          {t("share.disclaimer")}
        </p>

        {!isShared && (
          <div className="mt-3 flex justify-end">
            <button
              type="button"
              className="rounded-lg bg-[#f4f0e8] px-4 py-2 text-sm font-medium text-[#1c1c19] transition-colors hover:bg-white disabled:opacity-50"
              disabled={busy || choice !== "public"}
              onClick={selectPublic}
            >
              {t("share.createShareLink")}
            </button>
          </div>
        )}

        {error !== null && (
          <p className="mt-3 text-xs text-[#d98278]">{error}</p>
        )}
      </div>
    </div>
  );
}

function ShareOption({
  icon,
  title,
  subtitle,
  selected,
  disabled,
  onClick,
}: {
  icon: IconName;
  title: string;
  subtitle: string;
  selected: boolean;
  disabled: boolean;
  onClick(): void;
}) {
  return (
    <button
      type="button"
      disabled={disabled}
      onClick={onClick}
      className={`flex w-full items-center gap-3 px-3.5 py-3 text-left transition-colors disabled:cursor-default ${
        selected ? "bg-[#3f3f3a]" : "hover:bg-[#3a3a36]"
      }`}
    >
      <span className="grid h-8 w-8 shrink-0 place-items-center rounded-full bg-[#2a2a28] text-[#cfcbc1]">
        <Icon name={icon} size="18px" />
      </span>
      <span className="min-w-0 flex-1">
        <span className="block text-sm font-medium text-[#f4f0e8]">
          {title}
        </span>
        <span className="block text-sm text-[#a8a399]">{subtitle}</span>
      </span>
      {selected && (
        <Icon name="check" size="18px" className="shrink-0 text-[#5599e7]" />
      )}
    </button>
  );
}
