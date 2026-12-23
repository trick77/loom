import "@testing-library/jest-dom/vitest";
import { fireEvent, render, screen, waitFor } from "@testing-library/react";
import { beforeEach, expect, test, vi } from "vitest";

import * as api from "../api";
import { normalizeCommute, type TodayCommute } from "../api/commute";
import { AuthExpiredError } from "../api/http";
import { CommutePill } from "./CommutePill";

vi.mock("../api", async () => ({
  ...(await vi.importActual<typeof import("../api")>("../api")),
  hideCommute: vi.fn(),
}));

const hide = vi.mocked(api.hideCommute);

beforeEach(() => {
  hide.mockReset();
  hide.mockResolvedValue(undefined);
});

const jam: TodayCommute = {
  day: "2027-02-10",
  leg: "out",
  road: "A14",
  towards: "Luzern",
  level: "jam",
  speed: 24,
  normal: 98,
  usual: true,
  from: "Gisikon-Root",
  to: "Buchrain",
  incident: null,
};
const accident = {
  kind: "accident" as const,
  from: "Gisikon-Root",
  to: "Buchrain",
};

function show(commute: TodayCommute, onSessionExpired = vi.fn()) {
  render(<CommutePill commute={commute} onSessionExpired={onSessionExpired} />);
}

test.each<[string, Partial<TodayCommute>, string]>([
  [
    "a jam",
    {},
    "A14 traffic jam towards Luzern 24 instead of the usual 98 km/h between Gisikon-Root and Buchrain",
  ],
  [
    "a jam with its cause",
    { incident: accident, usual: false },
    "A14 traffic jam towards Luzern accident between Gisikon-Root and Buchrain, 24 instead of 98 km/h",
  ],
  [
    "an accident on a free road",
    { level: "", incident: { ...accident, to: "Gisikon-Root" } },
    "A14 accident towards Luzern at Gisikon-Root",
  ],
  [
    "slow on the first day",
    { level: "slow", speed: 50, normal: 0, from: "" },
    "A14 slow traffic towards Luzern 50 km/h at Buchrain",
  ],
])("says %s", (_, change, text) => {
  show({ ...jam, ...change });
  expect(screen.getByRole("button")).toHaveTextContent(text);
});

test("a click anywhere hides it for this way", async () => {
  show(jam);
  fireEvent.click(screen.getByText(/24 instead/));
  expect(screen.queryByRole("button")).not.toBeInTheDocument();
  expect(hide).toHaveBeenCalledWith("2027-02-10", "out");
  await Promise.resolve();
});

test("comes back when hiding failed, and signs out on an expired session", async () => {
  hide.mockRejectedValue(new AuthExpiredError());
  const expired = vi.fn();
  show(jam, expired);
  fireEvent.click(screen.getByRole("button"));
  expect(await screen.findByRole("button")).toBeInTheDocument();
  await waitFor(() => expect(expired).toHaveBeenCalled());
});

test("takes only what it has words for", () => {
  expect(normalizeCommute(undefined)).toBeNull();
  expect(normalizeCommute({ ...jam, leg: "sideways" })).toBeNull();
  expect(
    normalizeCommute({ ...jam, level: "", incident: { kind: "queue" } }),
  ).toBeNull();
  expect(normalizeCommute({ ...jam, incident: { kind: "queue" } })).toEqual(
    jam,
  );
});
