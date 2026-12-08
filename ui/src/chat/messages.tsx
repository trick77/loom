import {
  memo,
  type ComponentPropsWithoutRef,
  useCallback,
  useEffect,
  useMemo,
  useRef,
  useState,
} from "react";
import type { Components, ExtraProps } from "react-markdown";
import type { PluggableList } from "unified";
import Markdown from "react-markdown";
import { useTranslation } from "react-i18next";
import rehypeHighlight from "rehype-highlight";

import {
  markdownRemarkPlugins,
  normalizeMathDelimiters,
  rehypeKatexPlugin,
} from "./markdownConfig";

import {
  type ContentBlock,
  type Message,
  type MessagePastedText,
} from "../api";
import { captureSaving, IdeaCapture } from "../ideas/IdeaCapture";
import { IdeaCard, openIdeaPage } from "../ideas/IdeaCard";
import { ActionCard } from "./ActionCard";
import { PassageCard } from "../ideas/PassageCard";
import { useIdeaCapture, useOpenCapture } from "../ideas/IdeaCaptureContext";
import { cutExcerpt } from "../ideas/ideaText";
import { PROSE_ATTR } from "../ideas/selectionTarget";
import { MessageMetrics } from "../MessageMetrics";
import { formatMessageTime } from "../metrics";
import { ActivityTracePanel } from "./ActivityTracePanel";
import {
  downloadableResponse,
  formatReceivedKB,
  markdownToPlainText,
  markdownToSpeech,
  pendingFencedArtifact,
  type DownloadableResponse,
} from "./artifacts";
import { arrangeBlocks, messageBlocks } from "./contentBlocks";
import { compactURL } from "./compactURL";
import { Diagram, DiagramPending } from "./Diagram";
import {
  diagramMark,
  diagramSource,
  rehypeDiagramFences,
} from "./diagramFences";
import { PastedTextCard } from "./PastedTextCard";
import { stripPastedBlocks } from "./pastedText";
import {
  AttachmentPreview,
  isRevocablePreview,
} from "../components/AttachmentPreview";
import { MessageCitations } from "./Citations";
import { GeneratedArtifactCard } from "./GeneratedArtifactCard";
import { CheckIcon, DownloadIcon } from "./icons";
import { Icon } from "./Icon";
import { ImageLightbox } from "./ImageLightbox";
import { MarkdownImage } from "./MarkdownImage";
import { rehypeStreamFade } from "./streamFade";
import {
  rehypeSourcePills,
  SourcePill,
  PillHighlightProvider,
  SourcesOpenerProvider,
  SOURCE_PILL_TAG,
  webSourceMap,
  type DisplayMap,
  type SourceMap,
} from "./sourcePills";
import {
  assignDisplayNumbers,
  citeEntryLinks,
  citeSourceURLs,
} from "./sourceNumbering";
import {
  attachmentStatusLabel,
  isImageAttachment,
  type ComposerAttachment,
} from "./useDocumentAttachments";
import { downloadBlob } from "./download";
import { useCopyFeedback } from "../useCopyFeedback";

type MessageBubbleProps = {
  message: Message & {
    attachments?: ComposerAttachment[];
    hadAttachment?: boolean;
  };
  // The message a retry re-loads into the composer (the previous user message for an
  // assistant bubble). Carries its pasted blocks so retry re-stages chips rather than
  // flooding the composer with the folded inline paste.
  retryMessage: Pick<Message, "content" | "pastedTexts"> | null;
  onRetry?(content: string, pastedTexts?: MessagePastedText[]): void;
  /** Thread-level prompt-classifier category, shown as a pill in the assistant metrics row. */
  category?: string;
  /** The thread's cost through this message, for the Σ segment of the metrics row. */
  threadCostNanoUsd?: number;
  /** Read-only public share viewer: hide actions, metrics and citations. */
  publicView?: boolean;
};

// MessageBubble routes a message to the bubble for its role. The two bubbles
// are separate components (rather than an early return inside one) so each
// can call its own hooks, and each is memoized: the transcript re-renders on
// every streamed token, and nothing about a settled message changes then.
export function MessageBubble(props: MessageBubbleProps) {
  return props.message.role === "user" ? (
    <UserMessageBubble {...props} />
  ) : (
    <AssistantMessageBubble {...props} />
  );
}

const UserMessageBubble = memo(function UserMessageBubble({
  message,
  onRetry,
  publicView = false,
}: MessageBubbleProps) {
  const { t } = useTranslation();
  // Large pasted blocks were folded into content on send (so the model sees them);
  // strip them back out for display and render each matched block as a "Pasted"
  // chip, so the bubble shows the typed text, not the inline wall of paste (mirrors
  // claude.ai). Memoized so an unrelated list re-render (e.g. every streamed token)
  // does not re-run the scan over the full content. Runs for every role; assistant
  // messages carry no pastedTexts, so it is a cheap no-op there.
  const { text: displayContent, matched: pastedMatched } = useMemo(() => {
    const blocks = message.pastedTexts ?? [];
    return blocks.length > 0
      ? stripPastedBlocks(message.content, blocks)
      : { text: message.content, matched: [] as boolean[] };
  }, [message.content, message.pastedTexts]);
  const pastedTexts = message.pastedTexts ?? [];
  // The idea an idea's passage came from: a chip back to it (not in a share).
  const fromIdea = publicView
    ? undefined
    : pastedTexts.find(
        (pasted) => pasted.outside === true && pasted.ideaId !== undefined,
      );
  return (
    <div className="ui-user-message group ml-auto w-fit max-w-full md:max-w-[38.25rem]">
      {fromIdea?.ideaId !== undefined && (
        <div className="mt-2 flex justify-end">
          <button
            type="button"
            onClick={() => openIdeaPage(fromIdea.ideaId as string)}
            className="inline-flex h-[26px] max-w-full items-center gap-1.5 rounded-full bg-unread/12 px-2.5 font-sans text-[12px] text-unread-ink hover:bg-unread/20"
          >
            <Icon name="bulb" size="13px" className="shrink-0" />
            <span className="truncate">
              {t("ideas.fromIdea", { title: fromIdea.ideaTitle ?? "" })}
            </span>
          </button>
        </div>
      )}
      {message.attachments !== undefined && message.attachments.length > 0 && (
        <SentAttachments attachments={message.attachments} />
      )}
      {pastedMatched.some(Boolean) && (
        <div className="mt-2 flex flex-wrap justify-end gap-2">
          {pastedTexts.map((pasted, index) =>
            !pastedMatched[index] ? null : pasted.outside === true ? (
              <PassageCard
                key={`${message.id}-pasted-${index}`}
                text={pasted.text}
                source={pasted.source}
              />
            ) : (
              <PastedTextCard
                key={`${message.id}-pasted-${index}`}
                text={pasted.text}
                lineCount={pasted.lineCount}
              />
            ),
          )}
        </div>
      )}
      {displayContent !== "" && (
        <div className="ui-message-text ui-user-message-text mt-2 whitespace-pre-wrap break-words rounded-xl bg-[#111110] px-4 py-3 text-[#f3f0e8]">
          {displayContent}
        </div>
      )}
      {publicView && message.hadAttachment === true && <AttachmentNotShared />}
      {!publicView && (
        <MessageActions
          copyLabel={t("messages.copyMessage")}
          copyText={message.content}
          retryLabel={t("messages.retryMessage")}
          // Retry re-stages the collapsed pastes as chips (not the inline wall):
          // pass the stripped draft plus the blocks, so resend keeps the collapse.
          onRetry={() => onRetry?.(displayContent, message.pastedTexts)}
          // The sent message carries only its time (no token metrics) in the status line.
          metricsMessage={message}
          alignRight
        />
      )}
    </div>
  );
});

const AssistantMessageBubble = memo(function AssistantMessageBubble({
  message,
  retryMessage,
  onRetry,
  category,
  threadCostNanoUsd,
  publicView = false,
}: MessageBubbleProps) {
  const { t } = useTranslation();
  // Render the assistant message as a single ordered list of content blocks
  // (text / trace / artifact): prose and tool-activity panels in the order they
  // arrived, a tool's chart where the answer places it, else after them
  // (arrangeBlocks). The copy/retry/TTS + metrics footer renders ONCE at the
  // bottom; past trace panels render collapsed and inactive.
  const arranged = useMemo(
    () => arrangeBlocks(messageBlocks(message)),
    [message],
  );
  // The prose without placement lines: they are cut out of the text blocks.
  const proseText = useMemo(
    () =>
      arranged
        .map((item) => item.block)
        .filter(
          (block): block is Extract<ContentBlock, { type: "text" }> =>
            block.type === "text",
        )
        .map((block) => block.content)
        .join("\n\n"),
    [arranged],
  );
  // Build the [n] -> web-source map once per message so inline citation markers in
  // any text block resolve to source pills. Memoized so its identity is stable
  // across re-renders — a fresh Map each render would force react-markdown to
  // re-run the rehype pass on every streamed token.
  const sources = useMemo(
    () => webSourceMap(message.citations),
    [message.citations],
  );
  const copyText = useMemo(
    () => markdownToPlainText(citeSourceURLs(proseText, sources)),
    [proseText, sources],
  );
  const speechText = useMemo(
    () => markdownToSpeech(citeSourceURLs(proseText, sources)),
    [proseText, sources],
  );
  // Number the sources by the order the answer first cites them, so the prose opens
  // at [1] and the sidebar leads with the source actually used. MessageCitations
  // gets the full citation list and decides what to show from this map — it needs
  // every RAG chunk to count excerpts, and messages persisted before documents were
  // numbered carry no index at all.
  const numbering = useMemo(
    () => assignDisplayNumbers(proseText, message.citations),
    [proseText, message.citations],
  );
  const [sourcesOpen, setSourcesOpen] = useState(false);
  // What the reader pinned by clicking a marker, and which drawer row the cursor is
  // on. The nonce exists because clicking the same marker twice leaves `numbers`
  // identical — without it the drawer would not scroll back to the source the second
  // time. Selection is a replace, never an accumulation: two clicks are two questions,
  // not one growing one.
  const [selection, setSelection] = useState<{
    numbers: ReadonlySet<number>;
    nonce: number;
  }>({ numbers: new Set(), nonce: 0 });
  const [hoveredSource, setHoveredSource] = useState<number | undefined>(
    undefined,
  );
  // Closing the drawer drops the selection: it answers "which source backs this
  // sentence", and that question is over. Nothing clears it on mouse movement —
  // pinned and hovered look different, so there is nothing to disambiguate.
  const setDrawerOpen = (open: boolean) => {
    setSourcesOpen(open);
    if (!open) {
      setSelection((current) => ({
        numbers: new Set(),
        nonce: current.nonce,
      }));
      setHoveredSource(undefined);
    }
  };
  // Stable: it is the SourcesOpener context value every marker in the prose reads.
  const openSources = useCallback((numbers: number[]) => {
    setSourcesOpen(true);
    setSelection((current) => ({
      numbers: new Set(numbers),
      nonce: current.nonce + 1,
    }));
  }, []);
  const highlight = useMemo(
    () => ({ selected: selection.numbers, hovered: hoveredSource }),
    [selection.numbers, hoveredSource],
  );
  const prose = arranged.map(({ block, key }) => {
    const rendered = (
      <AssistantBlock
        key={`${message.id}-block-${key}`}
        block={block}
        sources={sources}
        display={numbering.display}
      />
    );
    // Text blocks are where a marked passage can become an idea (not in a
    // share: no capture there).
    return block.type === "text" && !publicView ? (
      <div key={`${message.id}-block-${key}`} {...{ [PROSE_ATTR]: message.id }}>
        {rendered}
      </div>
    ) : (
      rendered
    );
  });
  return (
    <div className="max-w-[46rem] space-y-3">
      {/* The drawer's state lives here, above both the prose and the Sources row,
          because either can open it: a marker in the answer and the footer row are
          two entry points to the same list. The highlight travels the other way —
          the drawer reports what it is showing, and the markers light up to match.
       *
       * A share renders the prose bare. Both providers are what turn a marker into a
       * button pointing at the drawer, and the share has no drawer — MessageCitations
       * is skipped just below — so providing them there would leave every marker a
       * button that opens nothing, with its outbound link taken away.
       *
       * This branch is live, not a precaution: buildShareSnapshot lets WEB citations
       * through the public whitelist (document citations are still dropped whole, and
       * the markers that cited them are stripped from the prose), so a shared message
       * does carry sources, the rehype pass does run, and the markers become links to
       * the pages they cite instead of buttons pointing at a drawer that is not
       * there. */}
      {publicView ? (
        prose
      ) : (
        <SourcesOpenerProvider onOpen={openSources}>
          <PillHighlightProvider highlight={highlight}>
            {prose}
          </PillHighlightProvider>
        </SourcesOpenerProvider>
      )}
      {/* Sources sit directly under the answer text, on their own line, above the
          copy/retry/TTS + metrics footer. */}
      {!publicView && (
        <MessageCitations
          citations={message.citations}
          display={numbering.display}
          sourcesOpen={sourcesOpen}
          onSourcesOpenChange={setDrawerOpen}
          selected={selection.numbers}
          selectionNonce={selection.nonce}
          onHoverSource={setHoveredSource}
        />
      )}
      {!publicView && (
        <MessageActions
          copyLabel={t("messages.copyResponse")}
          copyText={copyText}
          ideaSource={proseText}
          messageId={message.id}
          retryLabel={t("messages.retryResponse")}
          onRetry={
            retryMessage === null
              ? undefined
              : () => {
                  const blocks = retryMessage.pastedTexts ?? [];
                  onRetry?.(
                    stripPastedBlocks(retryMessage.content, blocks).text,
                    retryMessage.pastedTexts,
                  );
                }
          }
          metricsMessage={message}
          category={category}
          threadCostNanoUsd={threadCostNanoUsd}
          speakable
          speechText={speechText}
        />
      )}
    </div>
  );
});

// AttachmentNotShared is the subtle marker shown in a public share on a message
// that originally carried an uploaded file. The file itself is never shared (it
// stays private); this keeps an assistant reply that references "the file you
// sent" from reading as a non-sequitur.
function AttachmentNotShared() {
  const { t } = useTranslation();
  return (
    <div className="mt-2 flex items-center justify-end gap-1.5 text-xs italic text-[#8a857b]">
      <Icon name="attach" size="14px" />
      {t("messages.attachmentNotShared")}
    </div>
  );
}

// AssistantBlock renders one committed content block. Trace blocks become a
// collapsed, inactive activity panel; text blocks render prose (with
// downloadable/pending-fenced-artifact detection); artifact blocks render the
// generated-artifact card.
const AssistantBlock = memo(function AssistantBlock({
  block,
  sources,
  display,
}: {
  block: ContentBlock;
  sources?: SourceMap;
  display?: DisplayMap;
}) {
  if (block.type === "trace") {
    return <ActivityTracePanel events={block.events} active={false} />;
  }
  if (block.type === "artifact") {
    return <GeneratedArtifactCard artifact={block.artifact} />;
  }
  if (block.type === "idea") {
    return <IdeaCard card={block.idea} />;
  }
  if (block.type === "action") {
    return <ActionCard card={block.action} />;
  }
  return (
    <AssistantProse sources={sources} display={display}>
      {block.content}
    </AssistantProse>
  );
});

function SentAttachments({
  attachments,
}: {
  attachments: ComposerAttachment[];
}) {
  const imageAttachments = attachments.filter(isImageAttachment);
  const fileAttachments = attachments.filter(
    (attachment) => !isImageAttachment(attachment),
  );
  return (
    <div className="mb-2 space-y-2">
      {imageAttachments.length > 0 && (
        <div className="flex flex-wrap justify-end gap-2">
          {imageAttachments.map((attachment) => (
            <SentImageAttachment key={attachment.id} attachment={attachment} />
          ))}
        </div>
      )}
      {fileAttachments.length > 0 && (
        <div className="flex flex-wrap justify-end gap-2">
          {fileAttachments.map((attachment) => (
            <SentFileAttachment key={attachment.id} attachment={attachment} />
          ))}
        </div>
      )}
    </div>
  );
}

function useRevokeSentPreview(previewUrl: string | undefined) {
  useEffect(() => {
    const currentPreviewUrl = previewUrl;
    return () => {
      if (isRevocablePreview(currentPreviewUrl))
        URL.revokeObjectURL(currentPreviewUrl);
    };
  }, [previewUrl]);
}

function SentImageAttachment({
  attachment,
}: {
  attachment: ComposerAttachment;
}) {
  useRevokeSentPreview(attachment.previewUrl);

  // Once sent, the image lives on the server as an artifact. Prefer the stable
  // server preview URL the rehydrator computed (the small thumbnail for raster
  // images, or the original for SVGs) over the composer's ephemeral object URL,
  // which is revoked the moment the start screen is left (and gone after a reload)
  // — that revocation is exactly what turned the thumbnail into a placeholder. When
  // the preview is still a revocable blob (a freshly-sent image whose row hasn't
  // been rehydrated), fall back to the artifact's download URL by id.
  const src =
    attachment.previewUrl !== undefined &&
    !isRevocablePreview(attachment.previewUrl)
      ? attachment.previewUrl
      : attachment.artifactId !== undefined
        ? `/api/artifacts/${encodeURIComponent(attachment.artifactId)}/download`
        : attachment.previewUrl;

  return (
    <AttachmentPreview
      mimeType={attachment.mimeType}
      filename={attachment.filename}
      previewUrl={src}
      overlayLabel
      testId="sent-image-attachment"
      className="h-[76px] w-[76px] overflow-hidden rounded-lg border border-[#3e3d39] bg-[#242421]"
    />
  );
}

function SentFileAttachment({
  attachment,
}: {
  attachment: ComposerAttachment;
}) {
  useRevokeSentPreview(attachment.previewUrl);

  return (
    <div className="flex h-[92px] w-[210px] max-w-full overflow-hidden rounded-lg border border-[#3e3d39] bg-[#282826] text-left text-[#f3f0e8]">
      <AttachmentPreview
        mimeType={attachment.mimeType}
        filename={attachment.filename}
        previewUrl={attachment.previewUrl}
        className="grid h-full w-[82px] shrink-0 place-items-center bg-[#242421] text-[#c9c5bb]"
        fallbackBoxClassName="grid h-11 w-11 place-items-center rounded-md border border-[#55534d] bg-[#30302d]"
      />
      <div className="min-w-0 flex-1 px-3 py-2.5">
        <div className="ui-message-text truncate text-sm">
          {attachment.filename}
        </div>
        <div className="ui-meta-text mt-2 truncate text-[#aaa79e]">
          {attachmentStatusLabel(attachment)}
        </div>
      </div>
    </div>
  );
}

// CodeBlock is every fenced block of an answer. A ```mermaid fence that
// rehypeDiagramFences marked is a picture: drawn once closed, a placeholder
// while it still streams.
function CodeBlock(props: ComponentPropsWithoutRef<"pre"> & ExtraProps) {
  const mark = diagramMark(props.node);
  if (mark === "pending") return <DiagramPending />;
  if (mark === "draw" && props.node !== undefined)
    return <Diagram src={diagramSource(props.node)} />;
  return <PlainCodeBlock {...props} />;
}

function PlainCodeBlock({
  children,
  node: _node,
  ...props
}: ComponentPropsWithoutRef<"pre"> & ExtraProps) {
  const { t } = useTranslation();
  const preRef = useRef<HTMLPreElement | null>(null);
  const { status, copy } = useCopyFeedback(1500);
  const copied = status === "copied";

  const handleCopy = useCallback(() => {
    void copy(preRef.current?.textContent ?? "");
  }, [copy]);

  return (
    <div className="ui-codeblock">
      <button
        type="button"
        className="ui-codeblock-copy"
        onClick={handleCopy}
        aria-label={copied ? t("messages.copied") : t("messages.copyCode")}
        title={copied ? t("messages.copied") : t("messages.copyCode")}
      >
        {copied ? (
          <CheckIcon className="ui-swap-in h-4 w-4" />
        ) : (
          <Icon name="copy" size="1rem" />
        )}
      </button>
      <pre ref={preRef} {...props}>
        {children}
      </pre>
    </div>
  );
}

export const ProseMarkdown = memo(function ProseMarkdown({
  children,
  streaming = false,
  sources,
  display,
}: {
  children: string;
  streaming?: boolean;
  /** Web-source registry for resolving inline [n] citation markers to pills. */
  sources?: SourceMap;
  /** Persisted index -> reader-facing number, from assignDisplayNumbers. */
  display?: DisplayMap;
}) {
  // react-markdown runs its whole pipeline on every render, whatever its props:
  // what keeps a settled message from re-parsing on each streamed token is the
  // memo() around this component. The plugin list is memoized on its inputs and
  // the component map is a constant so they do not hand new work to the renderers
  // below; neither spares a parse.
  // rehypeKatex first so math renders before streamFade/sourcePills post-process the tree.
  const rehypePlugins = useMemo<PluggableList>(() => {
    const plugins: PluggableList = [
      rehypeKatexPlugin,
      rehypeHighlight,
      [rehypeDiagramFences, { streaming }],
    ];
    if (streaming) plugins.push(rehypeStreamFade);
    if (sources !== undefined && display !== undefined)
      plugins.push([rehypeSourcePills, sources, display]);
    return plugins;
  }, [streaming, sources, display]);
  // Rewrite any \(...\) / \[...\] the model emitted into the $-delimiters remark-math parses,
  // a bracketed source URL into its [n] marker (see citeSourceURLs), and an entry
  // source's linked title into the marker that becomes its footnote (see
  // citeEntryLinks). The numbering reads the same two rewrites.
  const normalized = useMemo(
    () =>
      normalizeMathDelimiters(
        citeEntryLinks(citeSourceURLs(children, sources), sources),
      ),
    [children, sources],
  );
  return (
    <div className="ui-message-text ui-markdown text-[#f3f0e8]">
      <Markdown
        remarkPlugins={markdownRemarkPlugins}
        rehypePlugins={rehypePlugins}
        components={markdownComponents}
      >
        {normalized}
      </Markdown>
    </div>
  );
});

// A link label that is itself a URL.
// labelIsHref reports whether a link's label is its own target, as GFM writes
// an autolink: "https://…" as is, "www.…" with "http://" in front. A label
// naming another URL than the target is never compacted: the shortened text
// would read as the target and hide where the link goes.
function labelIsHref(label: unknown, href: unknown): label is string {
  return (
    typeof label === "string" &&
    typeof href === "string" &&
    (label === href || `http://${label}` === href)
  );
}

// markdownComponents maps markdown elements to the app's renderers. Nothing in
// it depends on the message, so it is built once.
const markdownComponents = {
  a({ children, node: _node, ...props }) {
    // A link labelled with its own long URL (a bare or autolinked URL) shows it
    // compacted; the full URL stays the target and the tooltip. This also covers
    // a "[label](https://…" still streaming: until ")" arrives, GFM autolinks the
    // URL, which used to wrap over lines and then collapse into the label.
    const compact = labelIsHref(children, props.href)
      ? compactURL(children)
      : undefined;
    const shortened = compact !== undefined && compact !== children;
    return (
      <a
        {...props}
        title={shortened ? (props.title ?? props.href) : props.title}
        target="_blank"
        rel="noreferrer"
      >
        {shortened ? compact : children}
      </a>
    );
  },
  // Custom element emitted by rehypeSourcePills for each [n] citation.
  // Cast: react-markdown's Components type is keyed by HTML tag names, so a
  // custom element name isn't in the type — the runtime maps it fine.
  // Spread rather than pick: the plugin also sets data attributes on the
  // node (data-tight), and a hand-listed prop set silently drops them.
  [SOURCE_PILL_TAG]: (props: Record<string, unknown>) => (
    <SourcePill {...props} />
  ),
  img: MarkdownImage,
  pre: CodeBlock,
} as Components;

// AssistantProse renders one run of assistant prose with the
// downloadable/pending-fenced-artifact detection, but no action/metrics row — the
// single bottom footer is rendered once per message by MessageBubble. Used for
// each committed text block and for the live streaming text block.
export const AssistantProse = memo(function AssistantProse({
  children,
  streaming = false,
  sources,
  display,
}: {
  children: string;
  streaming?: boolean;
  /** Web-source registry for resolving inline [n] citation markers to pills. */
  sources?: SourceMap;
  /** Persisted index -> reader-facing number, from assignDisplayNumbers. */
  display?: DisplayMap;
}) {
  // Memoize on the text so the parsed artifact keeps a stable identity across
  // re-renders. SvgResponseBubble's blob effect keys on artifact.content; for a
  // data-URL SVG that content is a freshly-allocated buffer each parse, so without
  // this the effect would revoke + recreate the object URL on every parent render.
  const downloadable = useMemo(
    () => downloadableResponse(children),
    [children],
  );
  const pendingArtifact = useMemo(
    () => pendingFencedArtifact(children),
    [children],
  );

  if (downloadable !== null) {
    const { artifact, before, after } = downloadable;
    // SVG renders inline like a raster image; every other downloadable format
    // shows the plain download card.
    const Bubble =
      artifact.extension === "svg" ? SvgResponseBubble : DownloadResponseBubble;
    if (before === "" && after === "") {
      return <Bubble artifact={artifact} />;
    }
    return (
      <div className="ui-assistant-message group w-full space-y-3">
        {before !== "" && (
          <ProseMarkdown
            streaming={streaming}
            sources={sources}
            display={display}
          >
            {before}
          </ProseMarkdown>
        )}
        <Bubble artifact={artifact} />
        {after !== "" && (
          <ProseMarkdown
            streaming={streaming}
            sources={sources}
            display={display}
          >
            {after}
          </ProseMarkdown>
        )}
      </div>
    );
  }

  if (pendingArtifact !== null) {
    const { before, label, receivedBytes } = pendingArtifact;
    if (before === "") {
      return (
        <PendingDownloadResponseBubble
          label={label}
          receivedBytes={receivedBytes}
        />
      );
    }
    return (
      <div className="ui-assistant-message group w-full space-y-3">
        <ProseMarkdown
          streaming={streaming}
          sources={sources}
          display={display}
        >
          {before}
        </ProseMarkdown>
        <PendingDownloadResponseBubble
          label={label}
          receivedBytes={receivedBytes}
        />
      </div>
    );
  }

  return (
    <div className="ui-assistant-message group w-full">
      <ProseMarkdown streaming={streaming} sources={sources} display={display}>
        {children}
      </ProseMarkdown>
    </div>
  );
});

function MessageActions({
  copyLabel,
  copyText,
  ideaSource,
  messageId,
  retryLabel,
  onRetry,
  metricsMessage,
  category,
  threadCostNanoUsd,
  speakable = false,
  speechText = copyText,
  alignRight = false,
}: {
  copyLabel: string;
  copyText: string;
  /** What Read aloud says: the copied text without its diagrams. */
  speechText?: string;
  /** The answer's markdown, the passage of "Save as idea" (a stored thread
   *  offers it). Turned into plain text only when the bulb is clicked. */
  ideaSource?: string;
  messageId?: string;
  retryLabel: string;
  onRetry?: () => void;
  metricsMessage?: Message;
  category?: string;
  threadCostNanoUsd?: number;
  speakable?: boolean;
  alignRight?: boolean;
}) {
  const { t } = useTranslation();
  const { status: copyState, copy } = useCopyFeedback(1200, {
    showFailure: true,
  });
  const copied = copyState === "copied";
  const [speaking, setSpeaking] = useState(false);
  const speakingRef = useRef(false);
  useEffect(() => {
    speakingRef.current = speaking;
  }, [speaking]);

  // Stop any in-progress narration started here when the bubble unmounts.
  useEffect(
    () => () => void (speakingRef.current && window.speechSynthesis?.cancel()),
    [],
  );

  function handleCopy() {
    void copy(copyText);
  }

  function endSpeech() {
    window.speechSynthesis?.cancel();
    setSpeaking(false);
  }

  // Replicates AnythingLLM's native TTS exactly (it works reliably in Safari):
  // guard on the engine's own `speaking` flag, no cancel()/resume() before speak,
  // attach an `end` listener, then speak and flag speaking.
  function handleSpeak() {
    const synth = window.speechSynthesis;
    if (!synth) return;
    // Pausing this message while it speaks ends it; if another message is
    // speaking, ignore the click until that one is paused.
    if (synth.speaking && speakingRef.current) {
      endSpeech();
      return;
    }
    if (synth.speaking && !speakingRef.current) return;
    const utterance = new SpeechSynthesisUtterance(speechText);
    utterance.addEventListener("end", endSpeech);
    synth.speak(utterance);
    setSpeaking(true);
  }

  const copyButton = (
    <button
      className="grid h-6 w-5 place-items-center text-[#858178] hover:text-[#f3f0e8]"
      onClick={handleCopy}
      type="button"
      title={
        copyState === "failed" ? t("messages.copyFailed") : t("messages.copy")
      }
      aria-label={copyState === "failed" ? t("messages.copyFailed") : copyLabel}
    >
      {copied ? (
        <CheckIcon className="ui-swap-in h-[1rem] w-[1rem]" />
      ) : (
        <Icon name="copy" size="1rem" />
      )}
    </button>
  );
  const retryButton =
    onRetry !== undefined ? (
      <button
        className="grid h-6 w-5 place-items-center text-[#858178] hover:text-[#f3f0e8]"
        onClick={onRetry}
        type="button"
        title={t("messages.retry")}
        aria-label={retryLabel}
      >
        <Icon name="retry" size="0.875rem" />
      </button>
    ) : null;
  // The lightbulb: only in a stored thread (an incognito chat and a share
  // provide no capture) and for a message with a stored id.
  const capture = useIdeaCapture();
  const openCapture = useOpenCapture(capture, messageId);
  // The bulb's own capture (the whole answer), not a marked passage's.
  const captureOpen = openCapture !== null && openCapture.passage !== true;
  const bulbButton =
    capture !== null && messageId !== undefined && ideaSource !== undefined ? (
      <button
        className={`grid h-6 w-5 place-items-center transition-colors hover:text-[#f3f0e8] ${
          captureOpen ? "text-unread-ink" : "text-[#858178]"
        }`}
        // The open capture's outside-click ignores its own bulb: the click
        // below toggles it.
        data-idea-bulb={messageId}
        onClick={() => {
          // A capture being saved stays until its answer.
          if (captureSaving()) return;
          if (captureOpen) capture.close();
          else
            capture.open({
              messageId,
              // An idea keeps the answer's words, not its citation markers.
              excerpt: cutExcerpt(markdownToPlainText(ideaSource)),
            });
        }}
        type="button"
        title={t("ideas.capture.button")}
        aria-label={t("ideas.capture.button")}
        aria-expanded={captureOpen}
      >
        <Icon name="bulb" size="1rem" />
      </button>
    ) : null;
  const volumeButton = speakable ? (
    <button
      className={`grid h-6 w-5 place-items-center transition-colors hover:text-[#f3f0e8] ${
        speaking ? "text-[#f3f0e8]" : "text-[#858178]"
      }`}
      onClick={handleSpeak}
      type="button"
      title={speaking ? t("messages.stop") : t("messages.readAloud")}
      aria-label={
        speaking ? t("messages.stopReading") : t("messages.readAloud")
      }
    >
      <Icon name="volume" size="1rem" />
    </button>
  ) : null;

  // The user's own prompt: everything hugs the right edge, reading time → retry →
  // copy (copy furthest right). User messages carry no token metrics, so only the
  // message time shows — rendered as a plain span, no pill.
  if (alignRight) {
    const time = metricsMessage
      ? formatMessageTime(metricsMessage.createdAt)
      : "";
    return (
      <div className="mt-2 flex items-center justify-end gap-0.5">
        {time !== "" && (
          <span className="mr-1 font-sans text-[0.75rem] leading-[1.45rem] text-[#858178]">
            {time}
          </span>
        )}
        {retryButton}
        {copyButton}
      </div>
    );
  }

  // The assistant answer: copy sits leftmost, then read-aloud and retry, with the
  // time-led metrics status line pushed to the right edge (ml-auto inside MessageMetrics).
  return (
    <div className="relative mt-2 flex items-center gap-0.5">
      {copyButton}
      {volumeButton}
      {retryButton}
      {bulbButton}
      {metricsMessage && (
        <MessageMetrics
          message={metricsMessage}
          category={category}
          threadCostNanoUsd={threadCostNanoUsd}
        />
      )}
      {openCapture !== null && (
        // A capture of another passage of the same answer is a new form.
        <IdeaCapture key={openCapture.excerpt} request={openCapture} />
      )}
    </div>
  );
}

function PendingDownloadResponseBubble({
  label,
  receivedBytes,
}: {
  label: string;
  receivedBytes: number;
}) {
  const { t } = useTranslation();
  const progressText =
    receivedBytes > 0
      ? t("messages.receivingFileProgress", {
          received: formatReceivedKB(receivedBytes),
        })
      : t("messages.receivingFile");
  return (
    <div className="max-w-[26rem] rounded-lg border border-[#3e3d39] bg-[#282826] px-4 py-3 text-[#f3f0e8]">
      <div className="flex items-center gap-3">
        <div className="grid h-9 w-9 shrink-0 place-items-center rounded-md bg-[#3a3a37] text-[#c7c5bd]">
          <span
            aria-hidden="true"
            className="text-[10px] font-semibold uppercase leading-none tracking-tight"
          >
            {label}
          </span>
        </div>
        <div className="min-w-0 flex-1">
          <div className="ui-message-text truncate">
            {t("messages.labelResponse", { label })}
          </div>
          <div className="ui-meta-text text-[#aaa79e]">{progressText}</div>
        </div>
      </div>
    </div>
  );
}

function DownloadResponseBubble({
  artifact,
}: {
  artifact: DownloadableResponse;
}) {
  const { t } = useTranslation();
  return (
    <div className="max-w-[26rem] rounded-lg border border-[#3e3d39] bg-[#282826] px-4 py-3 text-[#f3f0e8]">
      <div className="flex items-center gap-3">
        <div className="grid h-9 w-9 shrink-0 place-items-center rounded-md bg-[#3a3a37] text-[#c7c5bd]">
          <span
            aria-hidden="true"
            className="text-[10px] font-semibold uppercase leading-none tracking-tight"
          >
            {artifact.label}
          </span>
        </div>
        <div className="min-w-0 flex-1">
          <div className="ui-message-text truncate">
            {t("messages.labelResponse", { label: artifact.label })}
          </div>
          <div className="ui-meta-text text-[#aaa79e]">
            {t("messages.readyToDownload")}
          </div>
        </div>
        <button
          className="grid h-8 w-8 shrink-0 place-items-center rounded-md bg-[#3a3a37] text-[#c7c5bd] transition-colors hover:bg-[#454540] hover:text-[#f3f0e8]"
          onClick={() => downloadEmbeddedArtifact(artifact)}
          type="button"
          title={t("messages.downloadResponse", { label: artifact.label })}
          aria-label={t("messages.downloadResponse", { label: artifact.label })}
        >
          <DownloadIcon />
        </button>
      </div>
    </div>
  );
}

// SvgResponseBubble renders a model-emitted SVG inline, the same way generated
// raster images appear, instead of offering only a download. The SVG is loaded
// through an <img> blob URL — never inline DOM or an <iframe> — so the browser's
// secure-image mode applies and any embedded <script>/onload in the (semi-trusted)
// model output cannot execute. The blob is typed image/svg+xml explicitly because
// <img> ignores blobs declared as anything else. SVGs usually carry only a
// viewBox (no intrinsic size), so the preview uses a min-height floor rather than
// reserving an aspect-ratio box.
function SvgResponseBubble({ artifact }: { artifact: DownloadableResponse }) {
  const { t } = useTranslation();
  const [previewUrl, setPreviewUrl] = useState("");
  const [lightboxOpen, setLightboxOpen] = useState(false);

  useEffect(() => {
    const url = URL.createObjectURL(
      new Blob([artifact.content], { type: "image/svg+xml" }),
    );
    // eslint-disable-next-line react-hooks/set-state-in-effect -- the object URL lives with the effect that revokes it
    setPreviewUrl(url);
    return () => URL.revokeObjectURL(url);
  }, [artifact.content]);

  const altText = t("messages.labelResponse", { label: artifact.label });
  const previewLabel = t("messages.previewResponse", { label: artifact.label });
  const downloadLabel = t("messages.downloadResponse", {
    label: artifact.label,
  });

  return (
    <div className="max-w-[28rem] overflow-hidden rounded-lg border border-[#3e3d39] bg-[#282826] text-[#f3f0e8]">
      <button
        className="block min-h-[16rem] w-full cursor-zoom-in bg-[#1f1f1d]"
        onClick={() => previewUrl !== "" && setLightboxOpen(true)}
        type="button"
        title={previewLabel}
        aria-label={previewLabel}
      >
        {previewUrl !== "" && (
          <img
            className="block max-h-[28rem] w-full object-contain"
            src={previewUrl}
            alt={altText}
            loading="lazy"
          />
        )}
      </button>
      <div className="flex items-center gap-3 px-4 py-3">
        <div className="min-w-0 flex-1">
          <div className="ui-message-text truncate">{altText}</div>
          <div className="ui-meta-text text-[#aaa79e]">
            {t("messages.readyToDownload")}
          </div>
        </div>
        <button
          className="grid h-8 w-8 shrink-0 place-items-center rounded-md bg-[#3a3a37] text-[#c7c5bd] transition-colors hover:bg-[#454540] hover:text-[#f3f0e8]"
          onClick={() => downloadEmbeddedArtifact(artifact)}
          type="button"
          title={downloadLabel}
          aria-label={downloadLabel}
        >
          <DownloadIcon />
        </button>
      </div>
      {lightboxOpen && previewUrl !== "" && (
        <ImageLightbox
          src={previewUrl}
          alt={altText}
          onClose={() => setLightboxOpen(false)}
          fill
        />
      )}
    </div>
  );
}

function downloadEmbeddedArtifact(artifact: DownloadableResponse) {
  downloadBlob(
    new Blob([artifact.content], { type: artifact.mimeType }),
    `ui-response.${artifact.extension}`,
  );
}
