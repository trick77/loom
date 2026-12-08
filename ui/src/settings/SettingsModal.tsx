import { useState, type ReactNode } from "react";
import { useTranslation } from "react-i18next";

import type { StravaOutcome } from "../api";
import { Icon, type IconName } from "../chat/Icon";
import { AppleMusicIcon, StravaIcon } from "../chat/icons";
import { AppleMusicPanel } from "./AppleMusicPanel";
import { PushPanel } from "./PushPanel";
import { SharedChatsPanel } from "./SharedChatsPanel";
import { StravaPanel } from "./StravaPanel";
import { UsagePanel } from "./UsagePanel";
import { useEscapeKey } from "../chat/useEscapeKey";

type SettingsSection = "usage" | "shares" | "push" | "appleMusic" | "strava";

// Feature sections show only to users the server allows them (`/api/me`).
type Feature = "push" | "appleMusic" | "strava";

const navIcon = (name: IconName) => (
  <Icon name={name} size="18px" className="shrink-0" />
);

const SECTIONS: {
  id: SettingsSection;
  labelKey: string;
  mark: ReactNode;
  feature?: Feature;
}[] = [
  { id: "usage", labelKey: "settings.usage", mark: navIcon("sliders") },
  { id: "shares", labelKey: "settings.sharedChats", mark: navIcon("upload") },
  {
    id: "push",
    labelKey: "settings.push.title",
    mark: navIcon("bell"),
    feature: "push",
  },
  {
    id: "appleMusic",
    labelKey: "settings.appleMusic.title",
    mark: <AppleMusicIcon />,
    feature: "appleMusic",
  },
  {
    id: "strava",
    labelKey: "settings.strava.title",
    mark: <StravaIcon />,
    feature: "strava",
  },
];

/**
 * SettingsModal — centered overlay modal with a left nav (Usage, Shared chats,
 * Apple Music and Strava when allowed). There is deliberately no search box
 * (per design). Back from Strava's consent page, stravaOutcome (read by the
 * shell before the URL changed) opens it on the Strava section.
 */
export function SettingsModal({
  onClose,
  appleMusic = false,
  strava = false,
  pushUserID = null,
  stravaOutcome = null,
}: {
  onClose(): void;
  appleMusic?: boolean;
  strava?: boolean;
  // pushUserID is the signed-in user when the server can push; null hides
  // the section.
  pushUserID?: string | null;
  stravaOutcome?: StravaOutcome | null;
}) {
  const { t } = useTranslation();
  const allowed: Record<Feature, boolean> = {
    appleMusic,
    strava,
    push: pushUserID !== null,
  };
  const sections = SECTIONS.filter(
    (entry) => entry.feature === undefined || allowed[entry.feature],
  );
  const [section, setSection] = useState<SettingsSection>(() =>
    stravaOutcome !== null && strava ? "strava" : "usage",
  );

  useEscapeKey(onClose);

  return (
    <div
      className="fixed inset-0 z-50 flex items-center justify-center bg-[rgba(0,0,0,0.5)] p-4 backdrop-blur-[2px] ui-scrim-in"
      role="dialog"
      aria-modal="true"
      aria-label={t("settings.title")}
      onClick={onClose}
    >
      <div
        className="flex h-[560px] w-full max-w-[960px] overflow-hidden rounded-2xl border border-[#343432] bg-[#262624] shadow-[0_24px_60px_rgba(0,0,0,0.5)] ui-dialog-in"
        onClick={(event) => event.stopPropagation()}
      >
        <nav className="w-[220px] shrink-0 border-r border-[#343432] bg-[#21211f] p-3">
          <div className="px-2 pb-2 pt-1 text-xs font-medium uppercase tracking-wide text-[#807d74]">
            {t("settings.title")}
          </div>
          {sections.map((entry) => (
            <button
              key={entry.id}
              className={`flex w-full items-center gap-2.5 rounded-md px-2.5 py-2 text-left text-sm transition-colors ${
                section === entry.id
                  ? "bg-[#343433] text-[#f4f0e8]"
                  : "text-[#cfcbc1] hover:bg-[#2a2a28]"
              }`}
              type="button"
              aria-current={section === entry.id ? "page" : undefined}
              onClick={() => setSection(entry.id)}
            >
              {entry.mark}
              {t(entry.labelKey)}
            </button>
          ))}
        </nav>
        <div className="relative flex-1 overflow-y-auto p-6">
          <button
            className="absolute right-4 top-4 grid h-8 w-8 place-items-center rounded-md text-[#aaa79e] hover:bg-[#2a2a28]"
            type="button"
            aria-label={t("settings.closeSettings")}
            onClick={onClose}
          >
            <Icon name="close" size="18px" />
          </button>
          {section === "usage" && <UsagePanel />}
          {section === "shares" && <SharedChatsPanel />}
          {section === "push" && pushUserID !== null && (
            <PushPanel userID={pushUserID} />
          )}
          {section === "appleMusic" && <AppleMusicPanel />}
          {section === "strava" && <StravaPanel outcome={stravaOutcome} />}
        </div>
      </div>
    </div>
  );
}
