import "@testing-library/jest-dom/vitest";
import {
  act,
  fireEvent,
  render,
  screen,
  waitFor,
} from "@testing-library/react";
import { beforeEach, expect, test, vi } from "vitest";

import * as api from "../api";
import { NotificationBell, NotificationsProvider } from "./NotificationBell";

// Bell mounts the bell as the shell does: under the provider, in the sidebar
// header or the rail. Those are different parents, so a placement switch
// remounts the bell but not the provider that holds the toast.
function Bell({
  placement,
  onOpen,
  onManageSchedules,
}: {
  placement: "header" | "rail";
  onOpen(notification: api.AppNotification): void;
  onManageSchedules(): void;
}) {
  const bell = (
    <NotificationBell
      placement={placement}
      onManageSchedules={onManageSchedules}
    />
  );
  return (
    <NotificationsProvider onOpen={onOpen}>
      {placement === "header" ? <header>{bell}</header> : <nav>{bell}</nav>}
    </NotificationsProvider>
  );
}

vi.mock("../api", async () => {
  const actual = await vi.importActual<typeof import("../api")>("../api");
  return {
    ...actual,
    unreadNotificationCount: vi.fn(),
    listNotifications: vi.fn(),
    markNotificationRead: vi.fn(),
    markAllNotificationsRead: vi.fn(),
  };
});

const run: api.AppNotification = {
  id: "n1",
  kind: "schedule_run",
  scheduleId: "s1",
  threadId: "th1",
  messageId: "m1",
  title: "Cinema scout",
  body: "Dune: Part Three opens 17 Dec at Arena, Avengers: Doomsday follows a week later.",
  createdAt: new Date().toISOString(),
  readAt: null,
};
const disabled: api.AppNotification = {
  ...run,
  id: "n2",
  kind: "schedule_disabled",
  title: "Hallenstadion tickets was disabled",
  body: "Two runs in a row took longer than 5 minutes.",
  readAt: "2026-10-23T10:00:00Z",
};

beforeEach(() => {
  vi.mocked(api.markNotificationRead).mockResolvedValue();
  vi.mocked(api.markAllNotificationsRead).mockResolvedValue();
  vi.mocked(api.listNotifications).mockResolvedValue([run, disabled]);
});

test("shows a dot while anything is unread, the inbox on click", async () => {
  vi.mocked(api.unreadNotificationCount).mockResolvedValue(1);
  const onOpen = vi.fn();
  const onManage = vi.fn();
  render(
    <Bell placement="header" onOpen={onOpen} onManageSchedules={onManage} />,
  );
  expect(await screen.findByTestId("notification-dot")).toBeInTheDocument();

  fireEvent.click(
    screen.getByRole("button", { name: /Notifications, some unread/ }),
  );
  const panel = await screen.findByRole("dialog", { name: "Notifications" });
  expect(panel).toBeInTheDocument();
  // Unread is what the inbox opens on.
  const allFilter = screen.getByRole("button", { name: "All" });
  expect(await screen.findByText("Cinema scout")).toBeInTheDocument();
  expect(
    screen.queryByText("Hallenstadion tickets was disabled"),
  ).not.toBeInTheDocument();

  fireEvent.click(allFilter);
  expect(
    screen.getByText("Hallenstadion tickets was disabled"),
  ).toBeInTheDocument();

  fireEvent.click(screen.getByText("Cinema scout"));
  expect(onOpen).toHaveBeenCalledWith(run);
  expect(api.markNotificationRead).toHaveBeenCalledWith("n1");
  await waitFor(() =>
    expect(screen.queryByTestId("notification-dot")).not.toBeInTheDocument(),
  );
  expect(screen.queryByRole("dialog")).not.toBeInTheDocument();

  fireEvent.click(screen.getByRole("button", { name: "Notifications" }));
  fireEvent.click(
    await screen.findByRole("button", { name: /Manage schedules/ }),
  );
  expect(onManage).toHaveBeenCalled();
});

test("an idea's follow-up reads as one, with its own title, and opens on click", async () => {
  const due: api.AppNotification = {
    ...run,
    id: "n3",
    kind: "idea_due",
    scheduleId: null,
    threadId: null,
    messageId: null,
    ideaId: "i1",
    title: "Vibe Kanban",
    body: "Lab week topic",
  };
  vi.mocked(api.listNotifications).mockResolvedValue([due]);
  vi.mocked(api.unreadNotificationCount).mockResolvedValue(1);
  const onOpen = vi.fn();
  render(
    <Bell placement="header" onOpen={onOpen} onManageSchedules={vi.fn()} />,
  );
  fireEvent.click(
    await screen.findByRole("button", { name: /Notifications, some unread/ }),
  );
  fireEvent.click(await screen.findByText("Follow-up: Vibe Kanban"));
  expect(onOpen).toHaveBeenCalledWith(due);
});

test("mark all read clears the dot", async () => {
  vi.mocked(api.unreadNotificationCount).mockResolvedValue(1);
  render(
    <Bell placement="rail" onOpen={vi.fn()} onManageSchedules={vi.fn()} />,
  );
  await screen.findByTestId("notification-dot");
  fireEvent.click(screen.getByRole("button", { name: /some unread/ }));
  fireEvent.click(await screen.findByRole("button", { name: "Mark all read" }));
  expect(api.markAllNotificationsRead).toHaveBeenCalled();
  expect(screen.queryByTestId("notification-dot")).not.toBeInTheDocument();
  fireEvent.pointerDown(document.body);
  await waitFor(() =>
    expect(screen.queryByRole("dialog")).not.toBeInTheDocument(),
  );
});

// showToast renders the bell and lets a focus poll find one new notification.
async function showToast(...later: number[]) {
  return showToastFor(1, ...later);
}

async function showToastFor(...found: number[]) {
  const counts = vi
    .mocked(api.unreadNotificationCount)
    .mockResolvedValueOnce(0);
  for (const n of found) counts.mockResolvedValueOnce(n);
  const view = render(
    <Bell placement="header" onOpen={vi.fn()} onManageSchedules={vi.fn()} />,
  );
  await waitFor(() =>
    expect(api.unreadNotificationCount).toHaveBeenCalledTimes(1),
  );
  await act(() => new Promise((resolve) => setTimeout(resolve, 20)));
  await act(async () => {
    window.dispatchEvent(new Event("focus"));
  });
  await screen.findByRole("status");
  return view;
}

test("a toast survives the rail collapsing", async () => {
  vi.mocked(api.unreadNotificationCount).mockReset();
  const view = await showToast();
  view.rerender(
    <Bell placement="rail" onOpen={vi.fn()} onManageSchedules={vi.fn()} />,
  );
  expect(screen.getByRole("status")).toHaveTextContent("Cinema scout");
});

test("news read elsewhere takes the toast with it", async () => {
  vi.mocked(api.unreadNotificationCount).mockReset();
  await showToast(0);
  await act(async () => {
    window.dispatchEvent(new Event(api.NOTIFICATIONS_CHANGED));
  });
  await waitFor(() =>
    expect(screen.queryByRole("status")).not.toBeInTheDocument(),
  );
});

const accident: api.AppNotification = {
  ...run,
  id: "n9",
  kind: "commute",
  scheduleId: null,
  threadId: null,
  messageId: null,
  title: "Accident on the A14 towards Luzern",
  body: "Between Gisikon-Root and Buchrain",
};

test("other news leaves the way to work's toast up, and is told once that was put away", async () => {
  vi.mocked(api.unreadNotificationCount).mockReset();
  vi.mocked(api.listNotifications).mockResolvedValue([accident]);
  await showToastFor(1, 2, 3);
  const poll = () =>
    act(async () => {
      window.dispatchEvent(new Event("focus"));
    });
  vi.mocked(api.listNotifications).mockResolvedValue([run, accident]);
  await poll();
  expect(screen.getByRole("status")).toHaveTextContent("Accident on the A14");
  fireEvent.keyDown(document, { key: "Escape" });
  expect(screen.queryByRole("status")).not.toBeInTheDocument();
  vi.mocked(api.listNotifications).mockResolvedValue([
    { ...run, id: "n10", title: "Morning paper" },
    run,
    accident,
  ]);
  await poll();
  expect(await screen.findByRole("status")).toHaveTextContent("Morning paper");
});

test("what disturbs the way to work is told in full and clicked away anywhere", async () => {
  vi.mocked(api.unreadNotificationCount).mockReset();
  // It came with other news, and before it: still the one shown.
  vi.mocked(api.listNotifications).mockResolvedValue([run, accident]);
  await showToastFor(2);
  const toast = screen.getByRole("status");
  expect(toast).toHaveTextContent("Accident on the A14 towards Luzern");
  expect(toast.querySelectorAll("button")).toHaveLength(1);
  fireEvent.click(screen.getByText("Between Gisikon-Root and Buchrain"));
  expect(screen.queryByRole("status")).not.toBeInTheDocument();
  expect(api.markNotificationRead).toHaveBeenCalledWith("n9");
});

test("a poll that finds something new shows a toast", async () => {
  vi.mocked(api.unreadNotificationCount)
    .mockResolvedValueOnce(0)
    .mockResolvedValueOnce(1)
    .mockResolvedValueOnce(3);
  const onOpen = vi.fn();
  render(
    <Bell placement="header" onOpen={onOpen} onManageSchedules={vi.fn()} />,
  );
  await waitFor(() =>
    expect(api.unreadNotificationCount).toHaveBeenCalledTimes(1),
  );
  // Let the first count land before the next poll compares against it.
  await act(() => new Promise((resolve) => setTimeout(resolve, 20)));
  await act(async () => {
    window.dispatchEvent(new Event("focus"));
  });
  const toast = await screen.findByRole("status");
  expect(toast).toHaveTextContent("Cinema scout");
  fireEvent.click(screen.getByRole("button", { name: "Open" }));
  expect(onOpen).toHaveBeenCalledWith(run);
  expect(screen.queryByRole("status")).not.toBeInTheDocument();

  await act(async () => {
    window.dispatchEvent(new Event("focus"));
  });
  expect(await screen.findByText("3 new notifications")).toBeInTheDocument();
  fireEvent.click(screen.getByRole("button", { name: "Open inbox" }));
  expect(
    await screen.findByRole("dialog", { name: "Notifications" }),
  ).toBeInTheDocument();
});
