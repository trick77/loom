import "@testing-library/jest-dom/vitest";
import { fireEvent, render, screen } from "@testing-library/react";
import { expect, test, vi } from "vitest";
import { ProseMarkdown } from "./chat/messages";

const codeSample = "```ts\nconst answer = 42;\n```";

test("applies syntax highlighting to fenced code blocks", () => {
  const { container } = render(<ProseMarkdown>{codeSample}</ProseMarkdown>);

  // rehype-highlight adds the .hljs class and token spans
  expect(container.querySelector("code.hljs")).not.toBeNull();
  expect(container.querySelector(".hljs-keyword")).not.toBeNull();
});

test("renders a copy button for each code block", () => {
  render(<ProseMarkdown>{codeSample}</ProseMarkdown>);
  expect(screen.getByRole("button", { name: "Copy code" })).toBeInTheDocument();
});

test("copies the code text to the clipboard and shows feedback", async () => {
  const writeText = vi.fn();
  vi.stubGlobal("navigator", { clipboard: { writeText } });

  render(<ProseMarkdown>{codeSample}</ProseMarkdown>);
  const button = screen.getByRole("button", { name: "Copy code" });
  expect(button.querySelector(".ui-swap-in")).toBeNull();

  fireEvent.click(button);

  expect(writeText).toHaveBeenCalledWith("const answer = 42;\n");
  expect(
    (
      await screen.findByRole("button", {
        name: "Copied",
      })
    ).querySelector(".ui-swap-in"),
  ).not.toBeNull();

  vi.unstubAllGlobals();
});

test("drops inline images with an unresolvable bare-filename src", () => {
  // The model sometimes re-embeds a generated image by its bare filename; that
  // can never resolve, so it must not render a broken-image placeholder.
  const { container } = render(
    <ProseMarkdown>{"![Lego Set](lego-selfie-set.png)"}</ProseMarkdown>,
  );
  expect(container.querySelector("img")).toBeNull();
});

test("renders a remote inline image once it is asked for", () => {
  const { container } = render(
    <ProseMarkdown>{"![x](https://example.com/img.png)"}</ProseMarkdown>,
  );
  const img = () =>
    container.querySelector('img[src="https://example.com/img.png"]');
  expect(img()).toBeNull();
  fireEvent.click(
    screen.getByRole("button", { name: "Load image from example.com: x" }),
  );
  expect(img()).not.toBeNull();
});
