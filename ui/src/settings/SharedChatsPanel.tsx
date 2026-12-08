import { useEffect, useState } from "react";
import { useTranslation } from "react-i18next";

import { disableShare, getMyShares, type ShareListItem } from "../api";
import { Icon } from "../chat/Icon";
import { useCopyFeedback } from "../useCopyFeedback";

// SharedChatsPanel lists the user's active and disabled shares with copy-link and
// revoke controls. It is the management surface referenced from Settings.
export function SharedChatsPanel() {
  const { t } = useTranslation();
  const [shares, setShares] = useState<ShareListItem[] | null>(null);
  const [error, setError] = useState<string | null>(null);
  const { copiedKey: copiedId, copy: copyToClipboard } =
    useCopyFeedback<string>(1500);

  useEffect(() => {
    let active = true;
    getMyShares()
      .then((items) => active && setShares(items))
      .catch(() => active && setError(t("settings.loadSharedFailed")));
    return () => {
      active = false;
    };
    // t is left out: a language switch must not refetch the list.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, []);

  async function revoke(item: ShareListItem) {
    try {
      await disableShare(item.threadId);
      setShares((current) =>
        (current ?? []).map((s) =>
          s.threadId === item.threadId ? { ...s, shared: false } : s,
        ),
      );
    } catch {
      setError(t("settings.disableLinkFailed"));
    }
  }

  async function copy(item: ShareListItem) {
    const url = item.shareUrl.startsWith("http")
      ? item.shareUrl
      : window.location.origin + item.shareUrl;
    if (!(await copyToClipboard(url, item.shareId)))
      setError(t("settings.copyLinkFailed"));
  }

  return (
    <section>
      <h1 className="font-serif text-2xl font-light tracking-tight text-[#f4f0e8]">
        {t("settings.sharedChats")}
      </h1>
      <p className="mt-1 text-sm text-[#a8a399]">
        {t("settings.sharedChatsDescription")}
      </p>

      {error !== null && <p className="mt-4 text-sm text-[#d98278]">{error}</p>}

      {shares !== null && shares.length === 0 && (
        <p className="mt-6 text-sm text-[#807d74]">
          {t("settings.noSharedChats")}
        </p>
      )}

      <div className="mt-4 divide-y divide-[#343432] border-y border-[#343432]">
        {(shares ?? []).map((item) => (
          <div key={item.shareId} className="flex items-center gap-3 py-3">
            <div className="min-w-0 flex-1">
              <div className="truncate text-sm text-[#f3f0e8]">
                {item.title || t("settings.untitled")}
              </div>
              <div className="mt-0.5 flex items-center gap-2 text-xs text-[#807d74]">
                <span>
                  {t("settings.snapshot", {
                    date: formatDate(item.snapshotAt),
                  })}
                </span>
                {!item.shared && (
                  <span className="text-[#9a8a6a]">
                    {t("settings.disabledSuffix")}
                  </span>
                )}
              </div>
            </div>
            {item.shared && (
              <button
                type="button"
                className="shrink-0 rounded-md border border-[#3a3a36] px-2.5 py-1 text-xs text-[#d5d2c9] transition-colors hover:bg-[#2a2a28]"
                onClick={() => void copy(item)}
              >
                {copiedId === item.shareId ? (
                  <span className="ui-swap-in">{t("settings.copied")}</span>
                ) : (
                  t("settings.copyLink")
                )}
              </button>
            )}
            {item.shared && (
              <button
                type="button"
                aria-label={t("settings.disableLink")}
                className="shrink-0 rounded-md border border-[#3a3a36] px-2.5 py-1 text-xs text-[#ec7e7e] transition-colors hover:bg-[#d03b3b] hover:text-white"
                onClick={() => void revoke(item)}
              >
                <span className="flex items-center gap-1.5">
                  <Icon name="eyeOff" size="14px" />
                  {t("settings.disable")}
                </span>
              </button>
            )}
          </div>
        ))}
      </div>
    </section>
  );
}

function formatDate(value: string): string {
  const date = new Date(value);
  if (Number.isNaN(date.getTime())) return "";
  return date.toLocaleDateString(undefined, {
    year: "numeric",
    month: "short",
    day: "numeric",
  });
}
