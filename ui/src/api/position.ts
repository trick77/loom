import { canGeolocate, currentPosition } from "../geolocation";

/** A turn asks the page that sent `sendId` where the user is now. */
export type PositionRequest = { id: string; sendId: string };

// A start for a train is wanted: a fix a minute old will do.
const positionOptions: PositionOptions = {
  enableHighAccuracy: false,
  maximumAge: 60 * 1000,
  timeout: 15 * 1000,
};

// The sends of this page: only their requests are answered here. The thread
// may be open on a second device, whose position is not where the user asks
// from. In the tab's session storage: a phone may reload the tab while the
// turn waits.
const sentKey = "loom.locatable-sends";
const maxSent = 20;
// A reattached stream replays its events: each request is answered once. Not
// kept over a reload, which may have cut the answer off; the server refuses
// a second one.
const answered = new Set<string>();

function sentHere(): string[] {
  try {
    return JSON.parse(sessionStorage.getItem(sentKey) ?? "[]") as string[];
  } catch {
    return [];
  }
}

// locateHeaders tells the server that this page can answer a request for the
// send. Browsers refuse geolocation outside a secure context.
export function locateHeaders(
  sendId: string | undefined,
): Record<string, string> {
  if (!sendId || !window.isSecureContext || !canGeolocate()) return {};
  try {
    sessionStorage.setItem(
      sentKey,
      JSON.stringify([...sentHere(), sendId].slice(-maxSent)),
    );
  } catch {
    return {}; // it would not know its own request
  }
  return { "X-Loom-Locate": "1" };
}

// answerPositionRequest asks the browser and posts the point, rounded to
// about a hundred metres, or that there is none. null when the request is
// not this page's to answer. Never rejects: an answer that does not arrive
// is the turn's timeout.
export function answerPositionRequest(
  threadId: string,
  request: PositionRequest,
): Promise<void> | null {
  if (!sentHere().includes(request.sendId) || answered.has(request.id))
    return null;
  answered.add(request.id);
  return answer(threadId, request.id);
}

async function answer(threadId: string, requestId: string): Promise<void> {
  const round = (v: number) => Math.round(v * 1000) / 1000;
  let point: object = { failed: true };
  try {
    const { coords } = await currentPosition(positionOptions);
    point = {
      latitude: round(coords.latitude),
      longitude: round(coords.longitude),
    };
  } catch {
    // Denied or not available: the turn is told so and asks the user.
  }
  try {
    await fetch(
      `/api/threads/${encodeURIComponent(threadId)}/messages:position`,
      {
        method: "POST",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify({ requestId, ...point }),
      },
    );
  } catch {
    // Offline: the turn goes on without it.
  }
}
