// The browser's position, asked for the start page's town and for a turn's
// start (api/position).

// positionWait bounds the whole ask: the browser's timeout starts only once
// the user allowed it, and a prompt dismissed without an answer (some
// browsers on "not now") never calls back.
const positionWait = 30 * 1000;

export function currentPosition(
  options: PositionOptions,
): Promise<GeolocationPosition> {
  return new Promise((resolve, reject) => {
    const timer = window.setTimeout(
      () => reject({ code: 3 } as GeolocationPositionError),
      positionWait,
    );
    navigator.geolocation.getCurrentPosition(
      (position) => {
        window.clearTimeout(timer);
        resolve(position);
      },
      (err) => {
        window.clearTimeout(timer);
        reject(err);
      },
      options,
    );
  });
}

// canGeolocate reports whether this browser can be asked for a position.
export function canGeolocate(): boolean {
  return typeof navigator !== "undefined" && "geolocation" in navigator;
}
