import "@testing-library/jest-dom/vitest";
import { fireEvent, render, screen, within } from "@testing-library/react";
import { expect, test } from "vitest";

import { ActivityTracePanel, fencedPython } from "./ActivityTracePanel";

test("renders a run_python step with its output and the code on request", () => {
  render(
    <ActivityTracePanel
      active
      initiallyExpanded
      events={[
        {
          id: "py1",
          type: "tool",
          name: "run_python",
          status: "failed",
          summary: {
            kind: "code",
            title: "Running Python",
            code: "print(df['Umsatz'].sum())",
          },
          preview: {
            kind: "codeResult",
            exitCode: 1,
            output: "KeyError: 'Umsatz'",
          },
        },
      ]}
    />,
  );

  const trace = screen.getByRole("status", { name: /loom activity trace/i });
  expect(within(trace).getByText("Running Python")).toBeInTheDocument();
  expect(within(trace).getByText("KeyError: 'Umsatz'")).toBeInTheDocument();
  expect(within(trace).getByText("Failed")).toBeInTheDocument();
  expect(within(trace).queryByText(/df\['Umsatz'\]/)).toBeNull();

  const toggle = within(trace).getByRole("button", { name: "Show code" });
  fireEvent.click(toggle);
  const code = trace.querySelector(".ui-activity-code");
  expect(code).toHaveTextContent("print(df['Umsatz'].sum())");
  fireEvent.click(within(trace).getByRole("button", { name: "Hide code" }));
  expect(trace.querySelector(".ui-activity-code")).toBeNull();
});

test("fencedPython outlasts backtick runs inside the code", () => {
  expect(fencedPython("x = 1")).toBe("```python\nx = 1\n```");
  expect(fencedPython('s = "````"')).toBe('`````python\ns = "````"\n`````');
});

test("a reasoning title replaces the working title", () => {
  render(
    <ActivityTracePanel
      active
      sweep
      workingTitle="Checking whether 1001 is prime"
      events={[
        {
          id: "reasoning-1",
          type: "reasoning",
          content: "Try small factors.",
          status: "running",
          title: "Factoring 1001 by small primes",
        },
      ]}
    />,
  );

  expect(
    screen.getByText("Factoring 1001 by small primes"),
  ).toBeInTheDocument();
  expect(screen.queryByText("Checking whether 1001 is prime")).toBeNull();
});
