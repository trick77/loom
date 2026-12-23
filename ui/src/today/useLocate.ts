import { useCallback, useRef, useState } from "react";

import {
  coarsePoint,
  locateHere,
  PlaceNotFoundError,
  type LocatedTown,
} from "../api";
import { AuthExpiredError } from "../api/http";
import { currentPosition } from "../geolocation";

// A town is all that is needed: no GPS fix, a position up to ten minutes old
// will do.
const positionOptions: PositionOptions = {
  enableHighAccuracy: false,
  maximumAge: 10 * 60 * 1000,
  timeout: 15 * 1000,
};

const geolocationDenied = 1;

/** Why locating failed: access denied, no position, no town there, or the
 * map provider busy (a retry may answer). */
export type LocateFailure = "denied" | "failed" | "noTown" | "retry";

// useLocate asks the browser for its position and keeps the town there as
// where the user is (over the memory's places). locate resolves to the town,
// or null with failure set; an expired session goes to onSessionExpired, it is
// no map provider to retry.
export function useLocate(onSessionExpired: () => void) {
  const [locating, setLocating] = useState(false);
  const [failure, setFailure] = useState<LocateFailure | null>(null);
  // A ref, not the state: a second click before the next render still sees
  // the first one running (the server would answer it 409, read as busy).
  const running = useRef(false);

  async function locate(): Promise<LocatedTown | null> {
    if (running.current) return null;
    running.current = true;
    setLocating(true);
    setFailure(null);
    try {
      let position: GeolocationPosition;
      try {
        position = await currentPosition(positionOptions);
      } catch (err) {
        setFailure(
          (err as GeolocationPositionError | undefined)?.code ===
            geolocationDenied
            ? "denied"
            : "failed",
        );
        return null;
      }
      try {
        return await locateHere(
          coarsePoint(position.coords.latitude, position.coords.longitude),
        );
      } catch (err) {
        if (err instanceof AuthExpiredError) {
          onSessionExpired();
          return null;
        }
        // Anything else but no town is the map provider busy or away.
        setFailure(err instanceof PlaceNotFoundError ? "noTown" : "retry");
        return null;
      }
    } finally {
      running.current = false;
      setLocating(false);
    }
  }

  const clearFailure = useCallback(() => setFailure(null), []);
  return { locating, failure, locate, clearFailure };
}
