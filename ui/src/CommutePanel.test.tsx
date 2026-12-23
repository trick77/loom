import "@testing-library/jest-dom/vitest";
import { fireEvent, render, screen, waitFor } from "@testing-library/react";
import { beforeEach, expect, test, vi } from "vitest";

import * as api from "./api";
import { CommutePanel } from "./CommutePanel";

vi.mock("./api", async () => ({
  ...(await vi.importActual<typeof import("./api")>("./api")),
  getCommute: vi.fn(),
  updateCommute: vi.fn(),
}));

const get = vi.mocked(api.getCommute);
const update = vi.mocked(api.updateCommute);

const commute: api.Commute = {
  legs: [
    {
      leg: "out",
      road: "A14",
      from: "Rotkreuz",
      to: "Luzern",
      points: [
        { code: "1", name: "Gisikon-Root" },
        { code: "2", name: "Buchrain" },
      ],
      days: [1, 2, 3, 4, 5],
      start: "07:00",
      end: "08:00",
    },
  ],
  problem: "",
  roads: [],
  paused: false,
  push: true,
};

beforeEach(() => {
  get.mockReset();
  update.mockReset();
  update.mockResolvedValue(undefined);
});

test("shows the way read from the memory and saves the switches", async () => {
  get.mockResolvedValue(commute);
  render(<CommutePanel />);
  expect(
    await screen.findByText("Rotkreuz to Luzern on the A14"),
  ).toBeInTheDocument();
  expect(
    screen.getByText("Monday to Friday, 07:00 to 08:00"),
  ).toBeInTheDocument();
  expect(screen.getByText("Gisikon-Root, Buchrain")).toBeInTheDocument();

  const push = screen.getByRole("switch", { name: /Push/ });
  fireEvent.click(push);
  expect(update).toHaveBeenLastCalledWith({ paused: false, push: false });
  await waitFor(() => expect(push).not.toBeChecked());

  fireEvent.click(screen.getByRole("switch", { name: "Check the traffic" }));
  expect(update).toHaveBeenLastCalledWith({ paused: true, push: false });
  await waitFor(() => expect(push).toBeDisabled());
});

test("a failed save says so and keeps the switch", async () => {
  get.mockResolvedValue({
    ...commute,
    legs: [{ ...commute.legs[0], days: [1, 3] }],
  });
  update.mockRejectedValue(new Error("down"));
  render(<CommutePanel />);
  expect(await screen.findByText(/^Monday, Wednesday,/)).toBeInTheDocument();
  const push = screen.getByRole("switch", { name: /Push/ });
  fireEvent.click(push);
  expect(await screen.findByRole("alert")).toHaveTextContent(
    "Could not be saved.",
  );
  expect(push).toBeChecked();
});

test("asks for the motorway when several fit", async () => {
  get.mockResolvedValue({
    ...commute,
    legs: [],
    problem: "road",
    roads: ["A14", "A4"],
  });
  render(<CommutePanel />);
  expect(await screen.findByText(/A14, A4/)).toBeInTheDocument();
  expect(screen.queryByRole("switch")).not.toBeInTheDocument();
});

test("shows nothing without a way to work", async () => {
  get.mockResolvedValue(null);
  const { container } = render(<CommutePanel />);
  await waitFor(() => expect(get).toHaveBeenCalled());
  expect(container).toBeEmptyDOMElement();
});
