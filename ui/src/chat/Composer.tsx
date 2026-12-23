import {
  useCallback,
  useEffect,
  useLayoutEffect,
  useRef,
  useState,
} from "react";
import { useTranslation } from "react-i18next";

import { ATTACHMENT_ACCEPT } from "../api";
import { AttachmentPreview } from "../components/AttachmentPreview";
import {
  attachAcceptedFiles,
  clipboardImageFiles,
  toSupportedImageFile,
  UNSUPPORTED_FILE_MESSAGE,
} from "./attachmentFiles";
import { Icon } from "./Icon";
import { useModelInfo } from "../useModelInfo";
import { useMediaQuery } from "./useMediaQuery";
import { STANDARD_SLOT } from "../api/model";
import { ModelPicker } from "./ModelPicker";
import { matchSlashCommand, slashSuggestions } from "./slashCommands";
import { PastedTextCard } from "./PastedTextCard";
import {
  quotesOutside,
  shouldCollapsePaste,
  type PastedText,
} from "./pastedText";
import { PassageCard } from "../ideas/PassageCard";
import {
  attachmentStatusLabel,
  isImageAttachment,
  type ComposerAttachment,
} from "./useDocumentAttachments";

export function Composer({
  variant,
  draft,
  isSending,
  canQueue = false,
  sendDisabled = false,
  placeholder,
  autoFocus = false,
  focusSignal,
  incognito = false,
  onDraftChange,
  onSend,
  onStop,
  onAttachFiles,
  onAttachError,
  attachments = [],
  onRemoveAttachment,
  pastedTexts = [],
  onAddPastedText,
  onRemovePastedText,
  chatSlot,
  onChatSlotChange,
}: {
  variant: "start" | "thread";
  draft: string;
  isSending: boolean;
  // While the answer streams, a send queues behind it instead of being
  // blocked; stop gets its own button. Queued messages carry text and pastes
  // only, so staged attachments hold the send back.
  canQueue?: boolean;
  sendDisabled?: boolean;
  placeholder: string;
  autoFocus?: boolean;
  // A counter the parent bumps to pull focus into the textarea (with the caret at
  // the end) — e.g. when a retry loads a message back in for editing. Focuses only
  // on an actual change, never on mount or an unrelated remount.
  focusSignal?: number;
  // Incognito mode: dashed outline and no attachment affordance (uploads persist,
  // so they are unavailable in an ephemeral thread).
  incognito?: boolean;
  onDraftChange(value: string): void;
  onSend(): void;
  onStop(): void;
  // Invoked with the files the user picked from the native chooser. When omitted,
  // the attach button is disabled (e.g. before a thread exists).
  onAttachFiles?(files: File[]): void;
  onAttachError?(message: string): void;
  attachments?: ComposerAttachment[];
  onRemoveAttachment?(id: string): void;
  // Large pastes collapsed into removable "Pasted" chips (see pastedText.ts).
  // When onAddPastedText is omitted, an oversized paste falls back to inline insertion.
  pastedTexts?: PastedText[];
  onAddPastedText?(text: string): void;
  onRemovePastedText?(id: string): void;
  // The thread's chat slot and its switch. Without onChatSlotChange the model
  // label stays a plain name.
  chatSlot?: string;
  onChatSlotChange?(slot: string): void;
}) {
  const { t } = useTranslation();
  const modelInfo = useModelInfo();
  const fileInputRef = useRef<HTMLInputElement>(null);
  // Slash-command typeahead: while the draft is a lone "/token", suggest matching
  // commands. `dismissed` hides the popover after Escape until the draft changes.
  const [selectedIndex, setSelectedIndex] = useState(0);
  const [suggestionsDismissed, setSuggestionsDismissed] = useState(false);
  const suggestions = suggestionsDismissed ? [] : slashSuggestions(draft);
  const showSuggestions = suggestions.length > 0;
  // `suggestions` recomputes synchronously from the draft, but selectedIndex is
  // only re-clamped by the effect below (which runs after paint). During the
  // render right after the draft narrows the list, selectedIndex can still point
  // past the end, so derive a clamped index for reads — keyboard completion and
  // the highlight must never index an undefined suggestion.
  const activeIndex = selectedIndex < suggestions.length ? selectedIndex : 0;
  useEffect(() => {
    // Keep the highlighted item in range as the draft narrows the matches.
    // eslint-disable-next-line react-hooks/set-state-in-effect -- re-clamped as the matches narrow
    setSelectedIndex((current) =>
      current >= suggestions.length ? 0 : current,
    );
  }, [suggestions.length]);
  // Base (empty) height per variant, preserved as the textarea's min-height so
  // the composer keeps its current look before any auto-grow kicks in.
  const textareaMinH = variant === "start" ? "min-h-[76px]" : "min-h-[56px]";
  const sendIconClass =
    variant === "thread" ? "h-4 w-4 -translate-y-px" : "h-4 w-4";
  const padX = "px-4 md:px-6";
  // A touch keyboard has no Shift+Enter: there Enter breaks the line and the
  // button sends. Cmd/Ctrl+Enter sends too: a tablet with a keyboard attached
  // still counts as touch.
  const enterSends = !useMediaQuery("(pointer: coarse)");
  // A paste-only message (empty textarea but a staged "Pasted" chip) is sendable.
  const hasContent = draft.trim() !== "" || pastedTexts.length > 0;
  const hasStagedRow = attachments.length > 0 || pastedTexts.length > 0;
  const queueing = isSending && canQueue;
  const canSend =
    !sendDisabled &&
    hasContent &&
    (!isSending || (canQueue && attachments.length === 0));
  // The submit button stops the answer, unless a send can queue: then stop is
  // a button of its own and submit sends.
  const submitStops = isSending && !canQueue;
  const actionButtonClass = submitStops
    ? "bg-[#3a3a37] text-[#eeeae2] hover:bg-[#4b4a46]"
    : "bg-accent text-[#eeeae2] hover:bg-accent-strong disabled:bg-[#3a3a37] disabled:text-muted";
  const textareaRef = useRef<HTMLTextAreaElement>(null);
  // Auto-grow: measure content height and apply it inline. The CSS max-height
  // caps the box; once content exceeds it, overflow-y-auto shows the scrollbar.
  // Direction of growth follows layout anchoring (the thread dock is sticky-bottom
  // -> grows upward; the start composer is top-anchored -> grows downward).
  // The form holds its height while the textarea is collapsed to measure: a
  // shorter composer shortens the thread's scroller, and WebKit clamps its
  // scrollTop in that forced layout. Every keystroke of a multi-line draft then
  // left the transcript off its bottom until the next stream event pulled it
  // back: the text above shook while typing during a turn.
  const autoGrow = useCallback(() => {
    const el = textareaRef.current;
    if (el === null) return;
    const form = el.parentElement;
    if (form !== null) form.style.minHeight = `${form.offsetHeight}px`;
    el.style.height = "auto";
    el.style.height = `${el.scrollHeight}px`;
    if (form !== null) form.style.minHeight = "";
  }, []);
  // Re-measure on every draft change (typing, and reset to base after send).
  useLayoutEffect(autoGrow, [autoGrow, draft]);
  useLayoutEffect(() => {
    if (autoFocus) textareaRef.current?.focus();
  }, [autoFocus]);
  // Focus the textarea (caret at the end) when the parent bumps focusSignal — e.g. a
  // retry loading a message back in. Compare against the previous value so this fires
  // only on an actual change, never on mount or an unrelated remount.
  const prevFocusSignal = useRef(focusSignal);
  useLayoutEffect(() => {
    if (focusSignal === prevFocusSignal.current) return;
    prevFocusSignal.current = focusSignal;
    const el = textareaRef.current;
    if (el === null) return;
    el.focus();
    el.setSelectionRange(el.value.length, el.value.length);
  }, [focusSignal]);
  // Re-measure when the textarea's width changes (window resize, breakpoint,
  // rotation) - a different width re-wraps the text and changes the needed
  // height. Guard on width only: autoGrow mutates the element's height, so
  // reacting to height changes too would re-trigger the observer.
  useLayoutEffect(() => {
    const el = textareaRef.current;
    if (el === null) return;
    let lastWidth = el.clientWidth;
    const observer = new ResizeObserver(() => {
      if (el.clientWidth === lastWidth) return;
      lastWidth = el.clientWidth;
      autoGrow();
    });
    observer.observe(el);
    return () => observer.disconnect();
  }, [autoGrow]);
  const attachFiles = useCallback(
    (files: File[]) => {
      attachAcceptedFiles({ files, onAttachFiles, onAttachError });
    },
    [onAttachError, onAttachFiles],
  );
  return (
    <>
      <form
        className={`ui-composer relative flex flex-col rounded-[20px] border ${incognito ? "border-dashed border-[#5a5852]" : "border-[#4b4a46]"} bg-[#2a2a28] shadow-[0_14px_24px_rgba(0,0,0,0.22)]`}
        onSubmit={(event) => {
          event.preventDefault();
          if (submitStops) {
            onStop();
            return;
          }
          if (sendDisabled || (queueing && !canSend)) return;
          onSend();
        }}
      >
        {hasStagedRow && (
          <div
            aria-label={
              attachments.length > 0
                ? t("composer.attachments")
                : t("composer.pastedText")
            }
            className={`ui-sidebar-scroll ${padX} flex-none overflow-y-auto pt-5 pb-2 max-h-[164px]`}
          >
            <div className="flex flex-wrap gap-2">
              {pastedTexts.map((pasted) => (
                <PastedTextPill
                  key={pasted.id}
                  pasted={pasted}
                  onRemove={onRemovePastedText}
                />
              ))}
              {attachments.map((attachment) => (
                <AttachmentPill
                  key={attachment.id}
                  attachment={attachment}
                  onRemove={onRemoveAttachment}
                />
              ))}
            </div>
          </div>
        )}
        <textarea
          ref={textareaRef}
          rows={1}
          className={`ui-composer-text ui-sidebar-scroll ${textareaMinH} w-full resize-none overflow-y-auto bg-transparent ${padX} ${hasStagedRow ? "pt-2" : "pt-5"} pb-3 text-[#f3f0e8] outline-none placeholder:text-[#aaa79e] max-h-[150px] md:max-h-[264px]`}
          placeholder={placeholder}
          value={draft}
          onPaste={(event) => {
            const text = event.clipboardData.getData("text/plain");
            // A pasted screenshot / image goes through the same staging + upload path
            // as the file picker and drag-drop. Only when attachments are available
            // (onAttachFiles defined — omitted e.g. in incognito) and the clipboard
            // carries no text: copying a cell range or rich content puts an image
            // rendering *alongside* the text, and there the text is what the user
            // meant — so a non-empty text/plain falls through to normal text paste.
            if (onAttachFiles !== undefined && text.trim() === "") {
              const clipboardImages = clipboardImageFiles(event.clipboardData);
              if (clipboardImages.length > 0) {
                // A clipboard image does nothing useful in a textarea, so suppress the
                // native paste whether or not the type is one we accept.
                event.preventDefault();
                const images = clipboardImages
                  .map(toSupportedImageFile)
                  .filter((file): file is File => file !== null);
                if (images.length > 0) attachFiles(images);
                // Mirror the picker/drag-drop feedback for an unsupported image type
                // (e.g. a TIFF/HEIC screenshot) rather than silently doing nothing.
                else onAttachError?.(UNSUPPORTED_FILE_MESSAGE);
                return;
              }
            }
            // A large or tall plain-text paste collapses into a removable "Pasted"
            // chip instead of flooding the textarea (char- or line-count threshold).
            if (onAddPastedText === undefined) return;
            if (!shouldCollapsePaste(text)) return;
            event.preventDefault();
            // preventDefault suppresses the native paste, which would normally also
            // replace any selected text. Since the paste becomes a chip rather than
            // inline text, drop the selected range ourselves so a "select-all + paste
            // to replace" gesture doesn't leave the old draft behind (it would
            // otherwise be sent alongside the pasted block).
            const target = event.currentTarget;
            const start = target.selectionStart ?? 0;
            const end = target.selectionEnd ?? 0;
            if (end > start)
              onDraftChange(draft.slice(0, start) + draft.slice(end));
            onAddPastedText(text);
          }}
          onChange={(event) => {
            // Any edit re-opens the popover a prior Escape had dismissed.
            setSuggestionsDismissed(false);
            onDraftChange(event.target.value);
          }}
          onKeyDown={(event) => {
            if (showSuggestions) {
              if (event.key === "ArrowDown") {
                event.preventDefault();
                setSelectedIndex(
                  (current) => (current + 1) % suggestions.length,
                );
                return;
              }
              if (event.key === "ArrowUp") {
                event.preventDefault();
                setSelectedIndex(
                  (current) =>
                    (current - 1 + suggestions.length) % suggestions.length,
                );
                return;
              }
              if (event.key === "Escape") {
                event.preventDefault();
                setSuggestionsDismissed(true);
                return;
              }
              if (event.key === "Tab") {
                event.preventDefault();
                onDraftChange(`/${suggestions[activeIndex].name}`);
                return;
              }
              if (event.key === "Enter" && !event.shiftKey) {
                event.preventDefault();
                // A fully typed command submits (runSlashCommand fires downstream);
                // a partial one first completes to the highlighted command.
                if (matchSlashCommand(draft) !== null) {
                  if (isSending ? queueing && canSend : !sendDisabled) onSend();
                } else {
                  onDraftChange(`/${suggestions[activeIndex].name}`);
                }
                return;
              }
            }
            if (
              event.key === "Enter" &&
              !event.shiftKey &&
              (enterSends || event.metaKey || event.ctrlKey)
            ) {
              event.preventDefault();
              if (isSending ? queueing && canSend : !sendDisabled) onSend();
            }
          }}
        />
        {showSuggestions && (
          <div className="absolute bottom-full left-3 z-10 mb-2 w-[280px] overflow-hidden rounded-xl border border-[#4b4a46] bg-[#2f2f2c] py-1 shadow-[0_14px_28px_rgba(0,0,0,0.32)] ui-pop-in origin-bottom-left">
            {suggestions.map((command, index) => (
              <button
                key={command.name}
                type="button"
                // Prevent the textarea from losing focus (which would fire before onClick).
                onMouseDown={(event) => event.preventDefault()}
                onClick={() => onDraftChange(`/${command.name}`)}
                onMouseEnter={() => setSelectedIndex(index)}
                className={`flex w-full items-baseline gap-2 px-3 py-1.5 text-left ${
                  index === activeIndex ? "bg-[#3a3a37]" : ""
                }`}
              >
                <span className="font-mono text-sm text-[#f3f0e8]">
                  /{command.name}
                </span>
                <span className="truncate text-xs text-[#aaa79e]">
                  {t(command.description)}
                </span>
              </button>
            ))}
          </div>
        )}
        <div className="flex h-[52px] flex-none items-center justify-between px-2 text-[#d8d4ca] md:h-11 md:px-6">
          {incognito ? (
            // Uploads persist (indexing / artifact rows), so they are unavailable in an
            // ephemeral incognito thread — the attach affordance is omitted entirely. The
            // empty span preserves the send button's right-alignment.
            <span aria-hidden />
          ) : (
            <button
              className="ui-composer-tool grid shrink-0 place-items-center leading-none disabled:opacity-40"
              type="button"
              aria-label={t("composer.addAttachment")}
              disabled={onAttachFiles === undefined}
              onClick={() => fileInputRef.current?.click()}
            >
              <Icon name="plus" size="24px" />
            </button>
          )}
          <input
            ref={fileInputRef}
            type="file"
            multiple
            accept={ATTACHMENT_ACCEPT}
            className="hidden"
            onChange={(event) => {
              const files = Array.from(event.target.files ?? []);
              // Reset so picking the same file again re-fires change.
              event.target.value = "";
              if (files.length > 0) attachFiles(files);
            }}
          />
          <div className="ui-meta-text flex min-w-0 items-center text-[#d8d4ca]">
            {/* The model label (display names from /api/model): a picker when
              the deployment offers a second slot, cut short where it does not
              fit; else a plain name, hidden on the narrowest widths. */}
            <ModelPicker
              slots={modelInfo?.slots ?? []}
              value={chatSlot ?? STANDARD_SLOT}
              fallbackName={modelInfo?.displayName}
              onChange={onChatSlotChange}
            />
            {queueing && (
              <button
                className="ui-composer-tool ml-2 grid h-7 w-7 shrink-0 place-items-center rounded-md bg-[#3a3a37] text-[#eeeae2] transition-colors hover:bg-[#4b4a46]"
                type="button"
                aria-label={t("composer.stopResponse")}
                onClick={() => onStop()}
              >
                <svg
                  className={sendIconClass}
                  viewBox="0 0 24 24"
                  aria-hidden="true"
                  fill="currentColor"
                >
                  <rect x="5.5" y="5.5" width="13" height="13" rx="2" />
                </svg>
              </button>
            )}
            <button
              className={`ui-composer-send ui-composer-tool ml-2 grid h-7 w-7 shrink-0 place-items-center rounded-md transition-colors disabled:cursor-not-allowed ${actionButtonClass}`}
              disabled={!submitStops && !canSend}
              type="submit"
              aria-label={
                submitStops
                  ? t("composer.stopResponse")
                  : queueing
                    ? t("composer.queueMessage")
                    : t("composer.sendMessage")
              }
            >
              {submitStops ? (
                <svg
                  className={sendIconClass}
                  viewBox="0 0 24 24"
                  aria-hidden="true"
                  fill="currentColor"
                >
                  <rect x="5.5" y="5.5" width="13" height="13" rx="2" />
                </svg>
              ) : (
                <svg
                  className={sendIconClass}
                  viewBox="0 0 24 24"
                  aria-hidden="true"
                  fill="none"
                >
                  <path
                    d="M12 19V5M6.5 10.5 12 5l5.5 5.5"
                    stroke="currentColor"
                    strokeWidth="2.4"
                    strokeLinecap="round"
                    strokeLinejoin="round"
                  />
                </svg>
              )}
            </button>
          </div>
        </div>
      </form>
      {quotesOutside(pastedTexts) && (
        // Why the answer to this message will not touch memories or
        // schedules: the passage is outside text (the server locks the turn).
        <p className="ui-meta-text mx-1 mt-2 flex items-center gap-1.5 text-[12px] text-muted">
          <Icon name="lock" size="13px" className="shrink-0" />
          {t("composer.quotesOutside")}
        </p>
      )}
    </>
  );
}

function AttachmentRemoveButton({
  label,
  onClick,
}: {
  label: string;
  onClick: () => void;
}) {
  return (
    <button
      className="absolute left-1 top-1 grid h-5 w-5 place-items-center rounded-full border border-[#64615a] bg-[#343432] text-[#d8d4ca] opacity-95 transition-colors hover:bg-[#44423d] hover:text-[#f3f0e8]"
      type="button"
      aria-label={label}
      onClick={onClick}
    >
      <Icon name="closeCircle" size="14px" />
    </button>
  );
}

// A large paste, rendered as a compact 120×120 "Pasted" chip echoing claude.ai
// (see PastedTextCard). Removable here in the composer; the same card renders
// statically in the sent message bubble (messages.tsx).
function PastedTextPill({
  pasted,
  onRemove,
}: {
  pasted: PastedText;
  onRemove?: (id: string) => void;
}) {
  if (pasted.outside === true)
    return (
      <PassageCard
        text={pasted.text}
        source={pasted.source}
        onRemove={
          onRemove === undefined ? undefined : () => onRemove(pasted.id)
        }
      />
    );
  return (
    <PastedTextCard
      text={pasted.text}
      lineCount={pasted.lineCount}
      onRemove={onRemove === undefined ? undefined : () => onRemove(pasted.id)}
    />
  );
}

function AttachmentPill({
  attachment,
  onRemove,
}: {
  attachment: ComposerAttachment;
  onRemove?: (id: string) => void;
}) {
  const { t } = useTranslation();
  const uploading =
    attachment.status === "uploading" || attachment.status === "processing";

  // An uploaded image shows as a compact thumbnail with its type as a pill badge
  // inside the image — identical to how it renders once sent (messages.tsx). Files,
  // which have no thumbnail, keep the wider card so the filename stays readable.
  if (isImageAttachment(attachment)) {
    return (
      <div
        className="group/attachment relative h-[76px] w-[76px] overflow-hidden rounded-lg border border-[#4b4a46] bg-[#2f2f2c] shadow-[0_8px_18px_rgba(0,0,0,0.18)]"
        title={attachment.filename}
      >
        <AttachmentPreview
          mimeType={attachment.mimeType}
          filename={attachment.filename}
          previewUrl={attachment.previewUrl}
          overlayLabel
          className="h-full w-full"
        />
        {uploading && (
          <span className="absolute inset-0 grid place-items-center bg-black/40">
            <Icon name="spinner" size="20px" className="text-[#f3f0e8]" />
          </span>
        )}
        {attachment.status === "error" && (
          <span className="absolute inset-x-0 bottom-0 truncate bg-[#5a2a27]/90 px-1.5 py-0.5 text-center text-[11px] text-[#f3d6d2]">
            {attachment.error ?? t("composer.uploadFailed")}
          </span>
        )}
        {onRemove !== undefined && (
          <AttachmentRemoveButton
            label={t("composer.removeAttachment", {
              filename: attachment.filename,
            })}
            onClick={() => onRemove(attachment.id)}
          />
        )}
      </div>
    );
  }

  const status = attachmentStatusLabel(attachment);
  return (
    <div className="group/attachment relative flex h-[76px] w-[180px] max-w-full overflow-hidden rounded-lg border border-[#4b4a46] bg-[#343432] text-[#f3f0e8] shadow-[0_8px_18px_rgba(0,0,0,0.18)]">
      <AttachmentPreview
        mimeType={attachment.mimeType}
        filename={attachment.filename}
        previewUrl={attachment.previewUrl}
        className="grid h-full w-[68px] shrink-0 place-items-center bg-[#2f2f2c]"
        fallbackBoxClassName="grid h-10 w-10 place-items-center rounded-md border border-[#55534d] bg-[#292927]"
      />
      <div className="min-w-0 flex-1 px-3 py-2">
        <div className="ui-message-text truncate">{attachment.filename}</div>
        <div className="ui-meta-text mt-2 truncate text-[#aaa79e]">
          {status}
        </div>
        {uploading && (
          <div className="mt-2 h-1 overflow-hidden rounded-full bg-[#232321]">
            <div className="h-full w-1/2 animate-[attachment-progress_1.1s_ease-in-out_infinite] rounded-full bg-accent" />
          </div>
        )}
      </div>
      {onRemove !== undefined && (
        <AttachmentRemoveButton
          label={t("composer.removeAttachment", {
            filename: attachment.filename,
          })}
          onClick={() => onRemove(attachment.id)}
        />
      )}
    </div>
  );
}
