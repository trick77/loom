import { useState } from "react";
import { useTranslation } from "react-i18next";
import type { TFunction } from "i18next";

import { AuthExpiredError, hideCommute, type TodayCommute } from "../api";
import { CarIcon } from "./CarIcon";

function stretch(t: TFunction, from: string, to: string): string {
  if (from !== "" && to !== "" && from !== to)
    return t("today.commute.between", { from, to });
  return from || to ? t("today.commute.at", { place: from || to }) : "";
}

function speed(t: TFunction, commute: TodayCommute): string {
  const { speed, normal, usual } = commute;
  if (normal === 0) return t("today.commute.speed", { speed });
  return t(usual ? "today.commute.speedUsual" : "today.commute.speedNormal", {
    speed,
    normal,
  });
}

// details is the incident with its place first, then how slow it is.
function details(t: TFunction, commute: TodayCommute): string {
  const { incident, level } = commute;
  if (incident === null)
    return [speed(t, commute), stretch(t, commute.from, commute.to)]
      .filter(Boolean)
      .join(" ");
  const where = stretch(t, incident.from, incident.to);
  if (level === "") return where;
  const what = t(`today.commute.kinds.${incident.kind}`);
  return `${[what, where].filter(Boolean).join(" ")}, ${speed(t, commute)}`;
}

// CommutePill is what disturbs the way to work, one line above the weather;
// a free road has none. A click anywhere on it takes it away for this way.
export function CommutePill({
  commute,
  onSessionExpired,
}: {
  commute: TodayCommute;
  onSessionExpired(): void;
}) {
  const { t } = useTranslation();
  const [hidden, setHidden] = useState(false);
  if (hidden) return null;
  const hide = () => {
    setHidden(true);
    hideCommute(commute.day, commute.leg).catch((err: unknown) => {
      setHidden(false);
      if (err instanceof AuthExpiredError) onSessionExpired();
    });
  };
  const { level, incident, road, towards } = commute;
  const what = t(
    level !== "" || incident === null
      ? `today.commute.levels.${level || "slow"}`
      : `today.commute.kinds.${incident.kind}`,
  );
  const grave =
    level === "jam" || (incident !== null && incident.kind !== "roadworks");
  return (
    <div className="-mb-3 flex" role="status">
      <button
        className={`flex items-start gap-2 rounded-2xl px-3 py-1.5 text-left text-[13px] font-medium ${grave ? "bg-aq-very-poor/13 text-aq-very-poor hover:bg-aq-very-poor/20" : "bg-aq-moderate/13 text-aq-moderate hover:bg-aq-moderate/20"}`}
        onClick={hide}
        title={t("today.commute.hide")}
        type="button"
      >
        <span className="mt-0.5">
          <CarIcon />
        </span>
        <span>
          {t("today.commute.headline", { road, what, towards })}{" "}
          <span className="font-normal opacity-85">{details(t, commute)}</span>
        </span>
      </button>
    </div>
  );
}
