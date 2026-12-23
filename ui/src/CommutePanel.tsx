import { useEffect, useState } from "react";
import { useTranslation } from "react-i18next";

import { getCommute, updateCommute, type Commute } from "./api";
import { Toggle } from "./schedules/ScheduleParts";
import { CarIcon } from "./today/CarIcon";

// weekdays names the days: a run of three or more as "Monday to Friday".
function weekdays(
  days: number[],
  language: string,
  range: (from: string, to: string) => string,
): string {
  const format = new Intl.DateTimeFormat(language, {
    weekday: "long",
    timeZone: "UTC",
  });
  // 1 January 2024 is a Monday.
  const names = days.map((d) => format.format(Date.UTC(2024, 0, d)));
  const run = days.every((d, i) => i === 0 || d === days[i - 1] + 1);
  return run && days.length > 2
    ? range(names[0], names[names.length - 1])
    : names.join(", ");
}

// CommutePanel shows the way to work loom read from the memory and watches
// for traffic, with its switches. The way itself is changed where it is
// stated: in the memory. Nothing without one.
export function CommutePanel() {
  const { t, i18n } = useTranslation();
  const [commute, setCommute] = useState<Commute | null>(null);
  const [saving, setSaving] = useState(false);
  const [failed, setFailed] = useState(false);

  useEffect(() => {
    let active = true;
    getCommute()
      .then((found) => {
        if (active) setCommute(found);
      })
      .catch(() => undefined);
    return () => {
      active = false;
    };
  }, []);

  if (commute === null) return null;

  const save = (switches: { paused: boolean; push: boolean }) => {
    setSaving(true);
    setFailed(false);
    updateCommute(switches)
      .then(() => setCommute({ ...commute, ...switches }))
      .catch(() => setFailed(true))
      .finally(() => setSaving(false));
  };

  return (
    <section
      aria-label={t("commute.heading")}
      className="rounded-2xl border border-[#343432] bg-[#1f1f1d] p-5"
    >
      <h2 className="flex items-center gap-1.5 text-sm font-medium text-[#ecece6]">
        <span className="text-[#d5d2c9]">
          <CarIcon size={20} />
        </span>
        <span>{t("commute.heading")}</span>
      </h2>
      <p className="mt-1.5 text-[13px] leading-5 text-[#8a887f]">
        {t("commute.description")}
      </p>

      {commute.problem !== "" && (
        <p className="mt-3 text-sm leading-5 text-unread-ink">
          {commute.problem === "road"
            ? t("commute.problemRoad", { roads: commute.roads.join(", ") })
            : t("commute.problemRoute")}
        </p>
      )}

      {commute.legs.length > 0 && (
        <>
          <ul className="mt-3 flex flex-col gap-3">
            {commute.legs.map((leg) => (
              <li key={leg.leg}>
                <div className="text-base leading-6 text-[#f3f0e8]">
                  {t("commute.leg", {
                    from: leg.from,
                    to: leg.to,
                    road: leg.road,
                  })}
                </div>
                <div className="text-[13px] leading-5 text-[#a8a59c]">
                  {weekdays(leg.days, i18n.language, (from, to) =>
                    t("commute.dayRange", { from, to }),
                  )}
                  , {t("commute.time", { start: leg.start, end: leg.end })}
                </div>
                <div className="text-xs leading-5 text-[#807d74]">
                  {leg.points.map((point) => point.name).join(", ")}
                </div>
              </li>
            ))}
          </ul>
          <div className="mt-4 flex flex-col gap-3 border-t border-[#343432] pt-4 text-sm text-[#ecece6]">
            <div className="flex items-center justify-between gap-4">
              <span>{t("commute.watch")}</span>
              <Toggle
                disabled={saving}
                label={t("commute.watch")}
                on={!commute.paused}
                onChange={(on) => save({ paused: !on, push: commute.push })}
              />
            </div>
            <div className="flex items-center justify-between gap-4">
              <span>
                {t("commute.push")}
                <span className="block text-xs leading-5 text-[#807d74]">
                  {t("commute.pushHint")}
                </span>
              </span>
              <Toggle
                disabled={saving || commute.paused}
                label={t("commute.push")}
                on={commute.push}
                onChange={(push) => save({ paused: commute.paused, push })}
              />
            </div>
          </div>
          {failed && (
            <p className="mt-3 text-sm text-danger" role="alert">
              {t("commute.saveFailed")}
            </p>
          )}
        </>
      )}
      <p className="mt-4 text-xs leading-5 text-[#807d74]">
        {t("commute.credit")}
      </p>
    </section>
  );
}
