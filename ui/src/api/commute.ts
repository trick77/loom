import { request, requestJSON } from "./http";

const INCIDENT_KINDS = [
  "accident",
  "closure",
  "obstruction",
  "breakdown",
  "lane",
  "weather",
  "roadworks",
] as const;

export type CommuteIncidentKind = (typeof INCIDENT_KINDS)[number];

/** What disturbs the way to work driven soon or now. */
export type TodayCommute = {
  /** "YYYY-MM-DD" and which way: what a click hides. */
  day: string;
  leg: "out" | "back";
  road: string;
  /** The town the way leads to. */
  towards: string;
  /** "": as fast as ever, an incident all the same. */
  level: "" | "slow" | "jam";
  /** km/h on the slowest stretch, from one junction to another; normal is
   * its speed otherwise (usual: at this time), 0 while not known. */
  speed: number;
  normal: number;
  usual: boolean;
  from: string;
  to: string;
  incident: { kind: CommuteIncidentKind; from: string; to: string } | null;
};

export type CommuteLeg = {
  leg: "out" | "back";
  road: string;
  from: string;
  to: string;
  points: { code: string; name: string }[];
  /** ISO weekdays, 1 is Monday. */
  days: number[];
  start: string;
  end: string;
};

export type Commute = {
  legs: CommuteLeg[];
  /** Why the way is not watched: the memory names no single motorway
   * (road, roads to choose from), or none leads there (route). */
  problem: "" | "road" | "route";
  roads: string[];
  paused: boolean;
  push: boolean;
};

// normalizeCommute takes the line only with something this page has words
// for: an incident of another kind is none.
export function normalizeCommute(raw: unknown): TodayCommute | null {
  if (raw === null || typeof raw !== "object") return null;
  const commute = raw as Partial<TodayCommute>;
  if (
    !commute.day ||
    !commute.road ||
    (commute.leg !== "out" && commute.leg !== "back")
  )
    return null;
  const level =
    commute.level === "slow" || commute.level === "jam" ? commute.level : "";
  const incident =
    commute.incident && INCIDENT_KINDS.includes(commute.incident.kind)
      ? commute.incident
      : null;
  if (level === "" && incident === null) return null;
  return {
    day: commute.day,
    leg: commute.leg,
    road: commute.road,
    towards: commute.towards ?? "",
    level,
    speed: commute.speed ?? 0,
    normal: commute.normal ?? 0,
    usual: commute.usual === true,
    from: commute.from ?? "",
    to: commute.to ?? "",
    incident,
  };
}

// getCommute is the way to work as loom read it from the memory; null when
// the memory names none or loom knows no traffic.
export async function getCommute(): Promise<Commute | null> {
  const answer = await requestJSON<{ commute: Commute | null }>(
    `/api/me/commute`,
    "failed to load the commute",
  );
  return answer.commute;
}

export async function updateCommute(switches: {
  paused: boolean;
  push: boolean;
}): Promise<void> {
  await request(`/api/me/commute`, "failed to save the commute", {
    method: "PATCH",
    json: switches,
  });
}

// hideCommute takes the line off the start page for this way today.
export async function hideCommute(day: string, leg: string): Promise<void> {
  await request(`/api/me/commute:hide`, "failed to hide the traffic", {
    method: "POST",
    json: { day, leg },
  });
}
