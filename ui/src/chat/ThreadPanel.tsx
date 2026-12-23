import {
  useCallback,
  useEffect,
  useLayoutEffect,
  useMemo,
  useRef,
  useState,
} from "react";
import { useTranslation } from "react-i18next";

import type { ActivityTraceEvent } from "../activityTrace";
import type {
  Citation,
  ContentBlock,
  Project,
  ShareInfo,
  Thread,
} from "../api";
import { SidebarOpenButton } from "../SidebarOpenButton";
import { ThreadActionsMenu } from "../ThreadActionsMenu";
import { ShareDialog } from "../share/ShareDialog";
import { ActivityTracePanel } from "./ActivityTracePanel";
import { Composer } from "./Composer";
import { arrangeBlocks } from "./contentBlocks";
import { ErrorText } from "./ErrorText";
import { GeneratedArtifactCard } from "./GeneratedArtifactCard";
import { Icon } from "./Icon";
import type { MessagePastedText } from "../api";
import { AssistantProse, MessageBubble } from "./messages";
import { webSourceMap } from "./sourcePills";
import { stableDisplayNumbers } from "./sourceNumbering";
import type { PastedText } from "./pastedText";
import { useComposerAttachments } from "./useComposerAttachments";
import type { ComposerAttachment } from "./useDocumentAttachments";
import { isNearBottom, previousUserMessages } from "./threadUtils";
import type { MessageWithActivityTrace } from "./types";
import { WindowFileDrop } from "./WindowFileDrop";
import { WorkingDot } from "./WorkingDot";
import { threadCostPrefix } from "../metrics";
import { useOutsideRefPointerDown } from "./useOutsidePointerDown";
import { QueuedMessages } from "./QueuedMessages";
import type { QueuedBubble } from "./useQueuedMessages";
import { IdeaCaptureProvider } from "../ideas/IdeaCaptureContext";
import { SelectionCapture } from "../ideas/SelectionCapture";
import { questionBefore } from "../ideas/ideaText";
import { IdeaCard } from "../ideas/IdeaCard";
import { ActionCard } from "./ActionCard";

// MESSAGE_FLASH_MS is how long a message opened by link stays highlighted:
// the .ui-message-flash animation's length, and the outline's under reduced
// motion (no animationend there).
export const MESSAGE_FLASH_MS = 1600;
// ANCHOR_MS is how long that message is held at the top while content above
// it still grows (images, highlighted code), unless the reader scrolls.
const ANCHOR_MS = 1500;

// holdOpenedMessage highlights a message opened by link and keeps it at the
// top while the content above it settles. reanchor returns false once the
// panel went back to following the latest message (a send, jump to bottom).
// It returns the release.
function holdOpenedMessage(
  transcript: HTMLElement,
  target: HTMLElement,
  reanchor: () => boolean,
): () => void {
  target.classList.remove("ui-message-flash");
  // Restart the animation when the same message is opened again.
  void target.offsetWidth;
  target.classList.add("ui-message-flash");
  const content = transcript.firstElementChild;
  let observer: ResizeObserver | null = null;
  const stopAnchor = () => observer?.disconnect();
  if (typeof ResizeObserver === "function" && content !== null) {
    observer = new ResizeObserver(() => {
      if (!reanchor()) stopAnchor();
    });
    observer.observe(content);
  }
  const unflash = () => target.classList.remove("ui-message-flash");
  // A child's own animation (a card's reveal) bubbles up: not the flash.
  const flashEnded = (event: AnimationEvent) => {
    if (event.target === target) unflash();
  };
  const anchorTimer = window.setTimeout(stopAnchor, ANCHOR_MS);
  const flashTimer = window.setTimeout(unflash, MESSAGE_FLASH_MS);
  target.addEventListener("animationend", flashEnded);
  // The reader takes over (wheel, touch, the scrollbar, a key anywhere): no
  // more re-anchoring.
  const userScroll = ["wheel", "touchstart", "pointerdown"] as const;
  userScroll.forEach((type) =>
    transcript.addEventListener(type, stopAnchor, {
      once: true,
      passive: true,
    }),
  );
  document.addEventListener("keydown", stopAnchor, { once: true });
  return () => {
    stopAnchor();
    unflash();
    window.clearTimeout(anchorTimer);
    window.clearTimeout(flashTimer);
    target.removeEventListener("animationend", flashEnded);
    userScroll.forEach((type) =>
      transcript.removeEventListener(type, stopAnchor),
    );
    document.removeEventListener("keydown", stopAnchor);
  };
}

export function ThreadPanel({
  thread,
  threadProject,
  share,
  onShareChange,
  deferredAttachNote,
  messages,
  draft,
  streamingBlocks,
  streamingSources,
  toolPending,
  locating = false,
  workingTitle = "",
  sendError,
  isSending,
  openThreadMenuID,
  onOpenSidebar,
  onDraftChange,
  pastedTexts,
  onAddPastedText,
  onRemovePastedText,
  chatSlot,
  onChatSlotChange,
  onSend,
  onStop,
  onRetry,
  queuedMessages = [],
  onCancelQueued,
  focusSignal,
  onOpenProject,
  onDeleteThread,
  onRenameThread,
  onAddToProject,
  onStarThread,
  onToggleThreadMenu,
  onCloseThreadMenu,
  onOpenSchedule,
  openAtAnswer = false,
  openAtMessageID = null,
  onOpenedAtMessage,
  onOpenIdea,
}: {
  /** Opens a saved idea; without it the thread offers no idea capture. */
  onOpenIdea?(ideaID: string): void;
  thread: Thread | null;
  /** Opens the thread at this message, highlighted for a moment (an idea's
   *  "Jump to the passage"). Unknown in the thread: opens as usual. */
  openAtMessageID?: string | null;
  /** Called once the thread was opened at openAtMessageID. */
  onOpenedAtMessage?(): void;
  /** The thread holds unread schedule news: it opens at the start of the
   *  latest answer, not at the end. Read once, as the thread opens. */
  openAtAnswer?: boolean;
  threadProject: Project | null;
  share: ShareInfo | null;
  onShareChange(next: ShareInfo | null): void;
  deferredAttachNote: string;
  messages: MessageWithActivityTrace[];
  draft: string;
  streamingBlocks: ContentBlock[];
  /** Web/RAG sources gathered so far in the live turn, pushed as the tools run. */
  streamingSources: Citation[];
  toolPending: boolean;
  /** The turn waits for the browser's position. */
  locating?: boolean;
  /** The live turn's first sweep line, from the user's message; "" until it arrives. */
  workingTitle?: string;
  sendError: string;
  isSending: boolean;
  openThreadMenuID: string | null;
  onDraftChange(value: string): void;
  pastedTexts: PastedText[];
  onAddPastedText(text: string): void;
  onRemovePastedText(id: string): void;
  // The thread\'s chat slot and its switch, passed to the composer.
  chatSlot?: string;
  onChatSlotChange?(slot: string): void;
  onSend(attachments?: ComposerAttachment[]): void | Promise<boolean>;
  onStop(): void;
  onRetry(content: string, pastedTexts?: MessagePastedText[]): void;
  /** Messages sent while the answer streams, waiting for the turn. */
  queuedMessages?: QueuedBubble[];
  onCancelQueued?(message: QueuedBubble): void;
  // Bumped by the parent when a retry loads a message into the composer, to refocus it.
  focusSignal?: number;
  onOpenProject(project: Project): void;
  onDeleteThread(thread: Thread): void;
  onRenameThread(thread: Thread): void;
  onAddToProject?(thread: Thread): void;
  onStarThread(thread: Thread, starred: boolean, menuKey: string): void;
  onToggleThreadMenu(menuKey: string): void;
  onCloseThreadMenu(): void;
  onOpenSidebar(): void;
  onOpenSchedule?(scheduleID: string): void;
}) {
  const { t } = useTranslation();
  // A scheduled run's thread links back to its schedule.
  const scheduleID = thread?.scheduleId ?? null;
  const transcriptRef = useRef<HTMLDivElement | null>(null);
  const headerMenuRef = useRef<HTMLDivElement | null>(null);
  const shouldStickToBottomRef = useRef(true);
  const scrollFrameRef = useRef<number | null>(null);
  const dockRef = useRef<HTMLDivElement>(null);
  // The latest run's answer: the message after the last prompt.
  const answerStartRef = useRef<HTMLDivElement | null>(null);
  const answerStartIndex = useMemo(() => {
    for (let index = messages.length - 1; index >= 0; index -= 1) {
      if (messages[index].role === "user") return index + 1;
    }
    return 0;
  }, [messages]);
  const [showJumpToBottom, setShowJumpToBottom] = useState(false);
  // Per-bubble derived data in one pass: the per-row helpers walked the
  // transcript from the start for every bubble, quadratic on long threads and
  // repeated on every streamed token.
  const cumulativeCost = useMemo(() => threadCostPrefix(messages), [messages]);
  const previousUser = useMemo(
    () => previousUserMessages(messages),
    [messages],
  );
  const [shareDialogOpen, setShareDialogOpen] = useState(false);
  // The thread has unshared content when its latest message is newer than the
  // share snapshot — this drives the dot badge and the "Update" affordance.
  const hasNewMessagesSinceShare =
    share?.shared === true &&
    thread?.lastMessageAt !== undefined &&
    new Date(thread.lastMessageAt).getTime() >
      new Date(share.snapshotAt).getTime();
  const headerMenuKey = thread === null ? null : `Header:${thread.id}`;
  const headerMenuOpen =
    headerMenuKey !== null && openThreadMenuID === headerMenuKey;
  // The live turn is an ordered block list (text / trace / artifact). The
  // currently-active activity panel is the LAST trace block; earlier completed
  // trace blocks render collapsed and inactive inline among the prose. The live
  // "Thinking" affordance and the auto-open latch derive from that active block's
  // events plus whether answer prose has begun streaming after it.
  const lastTraceBlockIndex = (() => {
    for (let index = streamingBlocks.length - 1; index >= 0; index -= 1) {
      if (streamingBlocks[index].type === "trace") return index;
    }
    return -1;
  })();
  const activeTraceEvents: ActivityTraceEvent[] =
    lastTraceBlockIndex === -1
      ? []
      : (
          streamingBlocks[lastTraceBlockIndex] as Extract<
            ContentBlock,
            { type: "trace" }
          >
        ).events;
  const hasActiveActivityTrace = activeTraceEvents.length > 0;
  // Resolve inline [n] markers against the sources delivered so far. Memoized on
  // the source list so the map identity is stable across token deltas — a fresh Map
  // each render would re-run the rehype pass on every delta.
  const streamingSourceMap = useMemo(
    () => webSourceMap(streamingSources),
    [streamingSources],
  );
  // Numbering is derived from the streamed prose, which grows once per token. The
  // scan is O(text) per render, but assignDisplayNumbers is append-only, so numbers
  // already on screen never change — only new ones are appended.
  const streamingProse = useMemo(
    () =>
      streamingBlocks
        .filter(
          (block): block is Extract<ContentBlock, { type: "text" }> =>
            block.type === "text",
        )
        .map((block) => block.content)
        .join("\n\n"),
    [streamingBlocks],
  );
  const streamingArrangement = useMemo(
    () => arrangeBlocks(streamingBlocks, true),
    [streamingBlocks],
  );
  // Only `display` is used while streaming — it numbers the inline markers. The
  // ordered source list is not rendered until the message settles. The numberer
  // remembers its last result so the map keeps its identity while the text grows
  // without a new citation: it is a prop of every live prose block, and a new one
  // per token re-parsed the blocks that were already finished.
  const [numberStreamingSources] = useState(stableDisplayNumbers);
  const streamingNumbering = useMemo(
    () => numberStreamingSources(streamingProse, streamingSources),
    [numberStreamingSources, streamingProse, streamingSources],
  );
  // Answer prose has begun once a non-empty text block exists after the active
  // trace block (the reasoning-free turn has no trace block, so any text block
  // counts). This is the block-model analog of the former `streamingText !== ""`.
  const answerTextStreaming = streamingBlocks.some(
    (block, index) =>
      block.type === "text" &&
      block.content !== "" &&
      index > lastTraceBlockIndex,
  );
  // While the turn is live, the activity panel is shown only once a real title
  // exists — the working title from the user's message or a reasoning title.
  // Before that the tail dots are the sole cue (no "Thinking" placeholder, and
  // never the raw-first-sentence summary fallback, which would flash a
  // half-formed heading). Once the turn ends (`!isSending`, e.g. a failed or
  // reasoning-free turn) the trace renders unconditionally with its static
  // summary so a completed/failed timeline is never swallowed. Because the live
  // panel only appears with a title, its label is always a title and always sweeps.
  const hasReasoningTitle = activeTraceEvents.some(
    (event) => event.type === "reasoning" && (event.title?.trim() ?? "") !== "",
  );
  const hasLiveTitle = hasReasoningTitle || workingTitle !== "";
  const activeTraceVisible =
    hasActiveActivityTrace && (hasLiveTitle || !isSending);
  // The live thinking window manages its own open/closed state: it opens once per
  // turn when there is something to show and stays open through the answer, then
  // collapses when the turn ends. There is no persisted preference; past traces
  // simply start collapsed (uncontrolled).
  const [liveTraceExpanded, setLiveTraceExpanded] = useState(false);
  // Once the final answer streams (and no tool is running or pending), the
  // reasoning phase is over. Only applies to traces that actually have reasoning,
  // so a reasoning-free turn stays "working" until it completes. `toolPending`
  // bridges the gap until a tool call the model has already started surfaces as a
  // running event, so streamed pre-tool preamble text never settles the phase
  // early. The active state also holds until the latest reasoning round's
  // background title has arrived, so the sweeping title never flips to a
  // raw-first-sentence fallback mid-stream.
  const hasReasoning = activeTraceEvents.some(
    (event) => event.type === "reasoning",
  );
  const toolRunning = activeTraceEvents.some(
    (event) => event.type === "tool" && event.status === "running",
  );
  const latestReasoning = activeTraceEvents.reduce<
    ActivityTraceEvent | undefined
  >((acc, event) => (event.type === "reasoning" ? event : acc), undefined);
  const latestReasoningTitled =
    latestReasoning?.type === "reasoning" &&
    (latestReasoning.title?.trim() ?? "") !== "";
  // The final answer is streaming: prose is going into the tail with no tool
  // running or pending. Pre-tool preamble text followed by a tool call is NOT the
  // answer — the `toolPending` bridge covers the beat before the call surfaces.
  const answerPhase = answerTextStreaming && !toolRunning && !toolPending;
  // The answer phase has begun for a reasoning turn (adds the reasoning gate to
  // `answerPhase`); reasoning-free turns settle on `answerPhase` alone below.
  const answerStarted = hasReasoning && answerPhase;
  // `reasoningSettled` is `answerStarted` plus the background reasoning title: it
  // gates the "Thinking" → abstract label flip, which must wait for the title so
  // the raw-first-sentence fallback never flashes mid-stream. The auto-collapse
  // below uses bare `answerStarted` instead, so the window collapses the instant
  // the answer starts rather than when the abstract happens to arrive.
  const reasoningSettled = answerStarted && latestReasoningTitled;
  // `liveTraceThinking` drives the panel's active state (the timeline "Done" cap
  // and the aria live-region), not the open/closed state: the panel stays open
  // through the answer even after the reasoning phase settles.
  const liveTraceThinking = isSending && !reasoningSettled;
  const liveTraceHasSomethingToShow =
    isSending && (hasActiveActivityTrace || answerTextStreaming);
  // `working` = the turn is live and no answer prose is streaming into the tail
  // yet (thinking / running tools / between steps). It drives both the tail dots
  // and whether the reasoning-title label shimmers. The dots sit at the very
  // bottom of the live turn (below all trace/text blocks), where auto-scroll keeps
  // them on screen — the "still working" cue the panel's top-anchored title loses
  // as the trace grows and scrolls off the top. Once answer text streams,
  // `answerTextStreaming` flips and the per-segment fade-in becomes the cue, so the
  // dots hide and the title stops sweeping; a later reasoning round drops it again
  // and they return.
  const working = isSending && sendError === "" && !answerPhase;
  // Auto-open/collapse the live thinking window by tracking which phase the turn is
  // in: open while there is reasoning/tool activity to show and the answer has not
  // begun, collapse once the answer starts. This is applied only on the transition
  // (the desired state flipping), so a manual toggle in between sticks until the
  // next phase change — and a turn that resumes reasoning after an answer (e.g. a
  // second round around a tool call) re-opens, then re-collapses on the next
  // answer. The turn ending resets everything and collapses the now-past trace.
  const liveTraceAutoExpanded = liveTraceHasSomethingToShow && !answerStarted;
  const liveTraceAutoExpandedRef = useRef(false);
  useEffect(() => {
    if (!isSending) {
      liveTraceAutoExpandedRef.current = false;
      // eslint-disable-next-line react-hooks/set-state-in-effect -- a reset keyed on the turn ending
      setLiveTraceExpanded(false);
      return;
    }
    if (liveTraceAutoExpanded !== liveTraceAutoExpandedRef.current) {
      liveTraceAutoExpandedRef.current = liveTraceAutoExpanded;
      setLiveTraceExpanded(liveTraceAutoExpanded);
    }
  }, [isSending, liveTraceAutoExpanded]);

  const refreshScrollState = useCallback(() => {
    const transcript = transcriptRef.current;
    if (transcript === null) return;
    // Only update the jump-to-bottom affordance here. Stick-to-bottom is never
    // re-engaged automatically: once the user scrolls away mid-stream it stays
    // disengaged until the next inference or an explicit jump-to-bottom.
    setShowJumpToBottom(!isNearBottom(transcript));
  }, []);

  const disengageAutoScroll = useCallback(() => {
    shouldStickToBottomRef.current = false;
    const transcript = transcriptRef.current;
    setShowJumpToBottom(transcript === null ? true : !isNearBottom(transcript));
  }, []);

  const handleWheel = useCallback(
    (event: React.WheelEvent<HTMLDivElement>) => {
      // A user wheel/trackpad gesture upward means they want to read back; stop
      // auto-scroll immediately so streaming content no longer yanks them down.
      if (event.deltaY < 0) disengageAutoScroll();
    },
    [disengageAutoScroll],
  );

  const scrollToLatest = useCallback(() => {
    const transcript = transcriptRef.current;
    if (transcript === null) return;
    const scroll = () => {
      transcript.scrollTop = transcript.scrollHeight;
    };
    scroll();
    if (scrollFrameRef.current !== null)
      window.cancelAnimationFrame(scrollFrameRef.current);
    scrollFrameRef.current = window.requestAnimationFrame(() => {
      scrollFrameRef.current = null;
      // Honour a user scroll that happened between the synchronous scroll above and this
      // frame: if they scrolled away, refreshScrollState cleared the flag, so don't yank
      // them back to the bottom.
      if (shouldStickToBottomRef.current) scroll();
    });
    shouldStickToBottomRef.current = true;
    setShowJumpToBottom(false);
  }, []);

  const pinToLatest = useCallback(() => {
    shouldStickToBottomRef.current = true;
    setShowJumpToBottom(false);
    scrollToLatest();
  }, [scrollToLatest]);

  const sendPinned = useCallback(
    (sentAttachments: ComposerAttachment[]) => {
      pinToLatest();
      return onSend(sentAttachments);
    },
    [onSend, pinToLatest],
  );
  const {
    attachNote,
    attachments,
    handleAttachError,
    handleAttachFiles,
    handleSendRequest,
    imageUploadPending,
    removeAttachment,
  } = useComposerAttachments(
    { threadId: thread?.id, projectId: threadProject?.id },
    sendPinned,
  );

  const handleRetryRequest = useCallback(
    (content: string, pastedTexts?: MessagePastedText[]) => {
      pinToLatest();
      onRetry(content, pastedTexts);
    },
    [onRetry, pinToLatest],
  );

  // Unread news opens at the start of its answer: a long report read from its
  // end is read backwards. The flag is read only as the thread opens, the
  // read that follows clears it.
  // A message to open at is read the same way, and again when the route
  // names another message of the thread already open.
  const openedThreadRef = useRef<string | null | undefined>(undefined);
  // Ends the highlight and the re-anchoring of the last message opened by
  // link; run on the next open and on unmount.
  const releaseOpenedRef = useRef<(() => void) | null>(null);
  useEffect(() => () => releaseOpenedRef.current?.(), []);
  // scrollToTop brings el to the top of the transcript, out of stick-to-bottom.
  const scrollToTop = useCallback(
    (transcript: HTMLElement, el: HTMLElement | null) => {
      shouldStickToBottomRef.current = false;
      if (scrollFrameRef.current !== null) {
        window.cancelAnimationFrame(scrollFrameRef.current);
        scrollFrameRef.current = null;
      }
      const padding = parseFloat(getComputedStyle(transcript).paddingTop) || 0;
      transcript.scrollTop =
        el === null
          ? 0
          : Math.max(
              0,
              transcript.scrollTop +
                el.getBoundingClientRect().top -
                transcript.getBoundingClientRect().top -
                padding,
            );
      setShowJumpToBottom(!isNearBottom(transcript));
    },
    [],
  );
  useLayoutEffect(() => {
    const threadID = thread?.id ?? null;
    const opening = `${threadID}|${openAtMessageID ?? ""}`;
    if (openedThreadRef.current === opening) return;
    const sameThread = openedThreadRef.current?.startsWith(`${threadID}|`);
    openedThreadRef.current = opening;
    const transcript = transcriptRef.current;
    const target =
      openAtMessageID === null || transcript === null
        ? undefined
        : Array.from(
            transcript.querySelectorAll<HTMLElement>("[data-message-id]"),
          ).find((el) => el.dataset.messageId === openAtMessageID);
    // Another thread, or another message: the last one's hold ends. Only the
    // param dropping (the shell cleaning the URL) leaves it running.
    if (!sameThread || target !== undefined) {
      releaseOpenedRef.current?.();
      releaseOpenedRef.current = null;
    }
    // Consumed, found or not: the shell drops the param from the URL.
    if (openAtMessageID !== null) onOpenedAtMessage?.();
    if (target !== undefined && transcript !== null) {
      scrollToTop(transcript, target);
      releaseOpenedRef.current = holdOpenedMessage(transcript, target, () => {
        // Back to following the latest message (a send): let go.
        if (shouldStickToBottomRef.current) return false;
        scrollToTop(transcript, target);
        return true;
      });
      return;
    }
    // The same thread, its message param only dropped: stay where it is.
    if (sameThread) return;
    if (openAtAnswer && transcript !== null) {
      scrollToTop(transcript, answerStartRef.current);
      return;
    }
    shouldStickToBottomRef.current = true;
    setShowJumpToBottom(false);
    scrollToLatest();
  }, [
    openAtAnswer,
    openAtMessageID,
    onOpenedAtMessage,
    scrollToLatest,
    scrollToTop,
    thread?.id,
  ]);

  useLayoutEffect(() => {
    if (shouldStickToBottomRef.current) {
      scrollToLatest();
      return;
    }
    refreshScrollState();
  }, [
    messages.length,
    refreshScrollState,
    scrollToLatest,
    sendError,
    activeTraceVisible,
    working,
    streamingBlocks,
    liveTraceExpanded,
  ]);

  // The composer dock is sticky inside the transcript: a draft wrapping to a
  // new line makes the transcript taller under a reader pinned to its bottom.
  // Follow it in the same frame, or the next stream event jumps the text by
  // that line. A reader who scrolled away stays where they are.
  useEffect(() => {
    const dock = dockRef.current;
    const transcript = transcriptRef.current;
    if (dock === null || transcript === null) return;
    let height = dock.offsetHeight;
    const observer = new ResizeObserver(() => {
      const grown = dock.offsetHeight - height;
      height = dock.offsetHeight;
      if (grown <= 0 || !shouldStickToBottomRef.current) return;
      const gapBefore =
        transcript.scrollHeight -
        transcript.clientHeight -
        transcript.scrollTop -
        grown;
      if (gapBefore <= 1) transcript.scrollTop = transcript.scrollHeight;
    });
    observer.observe(dock);
    return () => observer.disconnect();
  }, []);

  useEffect(() => {
    return () => {
      if (scrollFrameRef.current !== null)
        window.cancelAnimationFrame(scrollFrameRef.current);
    };
  }, []);

  useOutsideRefPointerDown(headerMenuOpen, headerMenuRef, onCloseThreadMenu);

  const panel = (
    <section className="flex h-svh min-h-0 flex-col">
      <header
        aria-label={t("thread.header")}
        className="ui-control-text flex h-9 shrink-0 items-center justify-between gap-3 border-b border-[#252523] px-4 text-[#d5d2c9]"
        role="banner"
      >
        <div className="flex min-w-0 items-center gap-2">
          <SidebarOpenButton onClick={onOpenSidebar} />
          <div
            ref={headerMenuRef}
            className="relative flex min-w-0 items-center"
          >
            <h1 className="flex min-w-0 max-w-[28ch] items-center gap-1 truncate font-sans font-normal sm:max-w-[48ch]">
              {threadProject !== null && thread !== null && (
                <>
                  <button
                    className="min-w-0 max-w-[12ch] truncate text-left text-[#d5d2c9] transition-colors hover:text-[#f3f0e8] sm:max-w-[22ch]"
                    onClick={() => onOpenProject(threadProject)}
                    type="button"
                  >
                    {threadProject.name}
                  </button>
                  <Icon
                    name="chevronRight"
                    size="16px"
                    className="shrink-0 text-[#77736a]"
                  />
                </>
              )}
              <span className="min-w-0 truncate">
                {thread?.title ?? t("common.newThread")}
              </span>
            </h1>
            {scheduleID !== null && (
              <button
                type="button"
                onClick={() => onOpenSchedule?.(scheduleID)}
                className="ml-2 inline-flex shrink-0 items-center gap-1.5 rounded-full border border-[#3a3a37] bg-[#2a2a28] py-px pl-2 pr-2.5 text-[12.5px] text-[#c9c6bd] hover:text-white"
              >
                <Icon name="clock" size="13px" className="text-accent-strong" />
                {t("thread.scheduleLabel")}
              </button>
            )}
            {thread !== null && headerMenuKey !== null && (
              <button
                aria-expanded={headerMenuOpen}
                aria-label={t("sidebar.openThreadActions")}
                className="ml-1 grid h-5 w-5 shrink-0 place-items-center rounded-md text-[#88857d] transition-colors hover:bg-[#2a2a28] hover:text-[#f3f0e8]"
                onClick={() => onToggleThreadMenu(headerMenuKey)}
                type="button"
              >
                <Icon
                  name={headerMenuOpen ? "chevronDown" : "chevronRight"}
                  size="16px"
                />
              </button>
            )}
            {thread !== null && headerMenuKey !== null && headerMenuOpen && (
              <ThreadActionsMenu
                menuKey={headerMenuKey}
                thread={thread}
                // Right edge under the chevron, but never left of the title:
                // under a title narrower than the menu it would be clipped.
                // The 168px is PlacedMenu's width in ThreadActionsMenu.tsx;
                // App.test.tsx holds the two together.
                className="left-[max(0px,calc(100%-168px))]"
                onDelete={onDeleteThread}
                onRename={onRenameThread}
                onShare={() => {
                  onCloseThreadMenu();
                  setShareDialogOpen(true);
                }}
                onAddToProject={onAddToProject}
                onStarChange={onStarThread}
              />
            )}
          </div>
        </div>
        <div className="flex shrink-0 items-center gap-2">
          {thread !== null && (
            <button
              type="button"
              aria-label={
                share?.shared === true
                  ? t("thread.manageSharing")
                  : t("thread.shareChat")
              }
              className="relative rounded-md bg-[#46453f] px-2.5 py-0.5 text-[#d6d3ca] transition-colors hover:bg-[#52514a] hover:text-[#f3f0e8]"
              onClick={() => setShareDialogOpen(true)}
            >
              {share?.shared === true ? t("thread.shared") : t("thread.share")}
              {hasNewMessagesSinceShare && (
                <span
                  aria-hidden
                  className="absolute -right-0.5 -top-0.5 h-2 w-2 rounded-full bg-[#c9a25f] ring-2 ring-[#1c1c19]"
                />
              )}
            </button>
          )}
        </div>
      </header>
      {thread !== null && shareDialogOpen && (
        <ShareDialog
          threadId={thread.id}
          share={share}
          hasNewMessages={hasNewMessagesSinceShare === true}
          onShareChange={onShareChange}
          onClose={() => setShareDialogOpen(false)}
        />
      )}
      <div className="relative min-h-0 flex-1">
        <div className="pointer-events-none absolute inset-x-0 top-0 z-10 h-8 bg-gradient-to-b from-bg to-transparent" />
        <div
          ref={transcriptRef}
          aria-label={t("thread.transcript")}
          className="ui-transcript flex h-full flex-col overflow-y-auto px-4 pt-10 [scrollbar-gutter:stable_both-edges] md:px-8"
          onScroll={refreshScrollState}
          onTouchMove={disengageAutoScroll}
          onWheel={handleWheel}
          role="region"
        >
          <div className="ui-thread-rail mx-auto w-full max-w-[720px] flex-1 space-y-6 pb-8">
            {messages.map((message, index) =>
              // A scheduled run's thread opens with the schedule's prompt: the
              // reader wants the answer, not the ask.
              scheduleID !== null &&
              index === 0 &&
              message.role === "user" ? null : (
                // Key off clientKey when present (an optimistic message keeps it across
                // reconcile to the persisted id) so the bubble's DOM node is stable.
                <div
                  key={message.clientKey ?? message.id}
                  ref={index === answerStartIndex ? answerStartRef : undefined}
                  data-message-id={message.id}
                  className="space-y-6"
                >
                  <MessageBubble
                    message={message}
                    retryMessage={
                      message.role === "assistant" ? previousUser[index] : null
                    }
                    onRetry={handleRetryRequest}
                    category={thread?.category}
                    threadCostNanoUsd={cumulativeCost[index]}
                  />
                </div>
              ),
            )}
            {/* The live streaming region is built as ONE keyed array so React's
                keyed reconciliation preserves DOM nodes across the turn. The active
                trace panel keeps the stable key "live-active-trace" so it reuses the
                SAME node as it grows across the turn. There is no pre-content
                placeholder: before the first reasoning title (or a tool) the tail
                dots are the only cue. */}
            {(() => {
              const elements: React.ReactNode[] = [];
              // Same order as the settled message (arrangeBlocks): a tool's
              // chart where the answer places it, else below the prose, so
              // the answer streams in above a chart drawn first. Keys hold
              // while a placement line splits a growing text block.
              streamingArrangement.forEach(({ block, index, key }) => {
                if (block.type === "text") {
                  if (block.content === "") return;
                  elements.push(
                    <AssistantProse
                      key={`stream-text-${key}`}
                      streaming
                      sources={streamingSourceMap}
                      display={streamingNumbering.display}
                    >
                      {block.content}
                    </AssistantProse>,
                  );
                  return;
                }
                if (block.type === "artifact") {
                  elements.push(
                    <GeneratedArtifactCard
                      key={`stream-artifact-${block.artifact.id}`}
                      artifact={block.artifact}
                    />,
                  );
                  return;
                }
                if (block.type === "idea") {
                  elements.push(
                    <IdeaCard
                      key={`stream-idea-${block.idea.ideaId}-${index}`}
                      card={block.idea}
                    />,
                  );
                  return;
                }
                if (block.type === "action") {
                  elements.push(
                    <ActionCard
                      key={`stream-action-${block.action.actionId}-${index}`}
                      card={block.action}
                    />,
                  );
                  return;
                }
                // Trace block: the active (last) one carries the live sweeping
                // reasoning title and stays expanded through the answer; earlier
                // completed trace blocks render collapsed and inactive. While the
                // turn is live the active panel is withheld until a real reasoning
                // title exists (so a tool that fires before that first title also
                // stays behind the dots); once the turn ends it renders regardless
                // (see `activeTraceVisible`) so a failed/completed trace still shows.
                const isActiveTrace = index === lastTraceBlockIndex;
                if (isActiveTrace && !activeTraceVisible) return;
                elements.push(
                  <ActivityTracePanel
                    key={
                      isActiveTrace
                        ? "live-active-trace"
                        : `stream-trace-${index}`
                    }
                    events={block.events}
                    active={isActiveTrace ? liveTraceThinking : false}
                    streaming={isActiveTrace ? isSending : false}
                    sweep={isActiveTrace ? working : false}
                    workingTitle={isActiveTrace ? workingTitle : ""}
                    expanded={isActiveTrace ? liveTraceExpanded : undefined}
                    onExpandedChange={
                      isActiveTrace ? setLiveTraceExpanded : undefined
                    }
                  />,
                );
              });
              // The working title arrives while the pre-answer gates still run,
              // before the model has streamed any reasoning or tool, so there is
              // no trace block to carry it yet. It gets the live panel on its
              // own, under the same key, so the first trace block takes over
              // this very node.
              if (
                lastTraceBlockIndex === -1 &&
                working &&
                workingTitle !== ""
              ) {
                elements.push(
                  <ActivityTracePanel
                    key="live-active-trace"
                    events={[]}
                    active
                    streaming
                    sweep
                    workingTitle={workingTitle}
                  />,
                );
              }
              return elements;
            })()}
            {/* No Sources row while streaming: the favicon pile appearing before
                there is an answer to attribute reads as clutter, and it shifts under
                the reader mid-sentence. The prose still carries live numbered
                markers, each a working link, so no source is unreachable; the row
                and its sidebar arrive once, with the settled message. */}
            {locating && (
              <p className="text-sm text-muted" role="status">
                {t("thread.locating")}
              </p>
            )}
            {working && <WorkingDot />}
            {sendError !== "" && <ErrorText>{sendError}</ErrorText>}
            <QueuedMessages
              messages={queuedMessages}
              onCancel={(message) => onCancelQueued?.(message)}
            />
          </div>
          <div
            ref={dockRef}
            aria-label={t("thread.composerDock")}
            className="pointer-events-none sticky bottom-0 -mx-4 bg-bg px-4 pb-[14px] pt-4 md:-mx-8 md:px-8"
          >
            <div className="pointer-events-none absolute inset-x-0 bottom-full h-8 bg-gradient-to-t from-bg to-transparent" />
            <div className="ui-thread-rail pointer-events-auto mx-auto w-full max-w-[754px]">
              <WindowFileDrop
                enabled={thread !== null}
                onAttachFiles={handleAttachFiles}
                onAttachError={handleAttachError}
              />
              <Composer
                variant="thread"
                draft={draft}
                focusSignal={focusSignal}
                isSending={isSending}
                canQueue={thread !== null}
                // A thread still loading (or failed to) has nothing to send
                // into: the send would start a new thread without its history.
                sendDisabled={imageUploadPending || thread === null}
                placeholder={t("thread.messagePlaceholder")}
                onDraftChange={onDraftChange}
                pastedTexts={pastedTexts}
                onAddPastedText={onAddPastedText}
                onRemovePastedText={onRemovePastedText}
                chatSlot={chatSlot}
                onChatSlotChange={onChatSlotChange}
                onSend={handleSendRequest}
                onStop={onStop}
                onAttachFiles={thread === null ? undefined : handleAttachFiles}
                onAttachError={handleAttachError}
                attachments={attachments}
                onRemoveAttachment={removeAttachment}
              />
              {(attachNote || deferredAttachNote) !== "" && (
                <div className="ui-meta-text mt-2 text-center text-[#858178]">
                  {attachNote || deferredAttachNote}
                </div>
              )}
              <div className="ui-meta-text mt-[14px] text-center text-[#858178]">
                {t("thread.disclaimer")}
              </div>
            </div>
          </div>
        </div>
        {showJumpToBottom && (
          <button
            aria-label={t("thread.jumpToLatest")}
            className="absolute bottom-40 left-1/2 grid h-9 w-9 -translate-x-1/2 place-items-center rounded-full border border-[#4b4a46] bg-[#2a2a28] text-[#f3f0e8] shadow-[0_10px_24px_rgba(0,0,0,0.35)] transition-colors hover:bg-[#343432]"
            onClick={scrollToLatest}
            title={t("thread.jumpToLatestTitle")}
            type="button"
          >
            <svg
              aria-hidden="true"
              className="h-4 w-4"
              fill="none"
              viewBox="0 0 24 24"
            >
              <path
                d="M12 5v14M6.5 13.5 12 19l5.5-5.5"
                stroke="currentColor"
                strokeLinecap="round"
                strokeLinejoin="round"
                strokeWidth="2.2"
              />
            </svg>
          </button>
        )}
      </div>
    </section>
  );
  // The question an answer replied to, shown in its capture (the server
  // takes its own copy on save).
  const questionFor = (messageId: string) =>
    questionBefore(messages, messageId);
  // A stored thread offers "Save as idea" under its answers. The provider is
  // always there (its value null without one) so the panel never remounts.
  return (
    <IdeaCaptureProvider
      threadId={onOpenIdea === undefined ? null : (thread?.id ?? null)}
      threadTitle={thread?.title ?? ""}
      questionFor={questionFor}
      onOpenIdea={onOpenIdea}
    >
      {panel}
      <SelectionCapture />
    </IdeaCaptureProvider>
  );
}
