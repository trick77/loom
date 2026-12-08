import { useEffect, useRef, useState } from "react";
import { useTranslation } from "react-i18next";

import type { Project } from "../api";
import { Icon } from "../chat/Icon";
import { useEscapeKey } from "../chat/useEscapeKey";

export function ProjectDialog({
  project,
  error,
  disabled,
  onCancel,
  onSubmit,
}: {
  project: Project | null;
  error: string;
  disabled: boolean;
  onCancel(): void;
  onSubmit(input: { name: string; description: string }): void;
}) {
  useEscapeKey(onCancel);
  const { t } = useTranslation();
  const [name, setName] = useState(project?.name ?? "");
  const [description, setDescription] = useState(project?.description ?? "");
  const isCreate = project === null;
  const title = isCreate
    ? t("projects.dialog.createTitle")
    : t("projects.actions.editDetails");

  useEffect(() => {
    // eslint-disable-next-line react-hooks/set-state-in-effect -- re-seeded whenever the project changes
    setName(project?.name ?? "");
    setDescription(project?.description ?? "");
  }, [project]);

  // Closing hands focus back to whatever opened the dialog (read before the
  // name field took it), so keyboard users keep their place instead of
  // landing on <body>. Deferred and checked: StrictMode runs this cleanup
  // once right after mount, and restoring then pulled focus out of the name
  // field into the opener behind the dialog.
  const [opener] = useState(() =>
    document.activeElement instanceof HTMLElement
      ? document.activeElement
      : null,
  );
  const mounted = useRef(false);
  useEffect(() => {
    mounted.current = true;
    return () => {
      mounted.current = false;
      queueMicrotask(() => {
        if (!mounted.current && opener?.isConnected) opener.focus();
      });
    };
  }, [opener]);

  return (
    <div className="fixed inset-0 z-50 grid place-items-center bg-[rgba(0,0,0,0.5)] px-4 backdrop-blur-[2px] ui-scrim-in">
      <form
        aria-label={title}
        className="w-full max-w-[520px] rounded-[10px] border border-[#55524b] bg-[#383834] p-6 shadow-[0_24px_60px_rgba(0,0,0,0.45)] ui-dialog-in"
        role="dialog"
        onSubmit={(event) => {
          event.preventDefault();
          const trimmed = name.trim();
          if (trimmed !== "")
            onSubmit({ name: trimmed, description: description.trim() });
        }}
      >
        <div className="flex items-center justify-between gap-4">
          <h2 className="font-sans text-[22px] font-semibold text-[#f4f0e8]">
            {title}
          </h2>
          <button
            className="leading-none text-[#d5d2c9] hover:text-white"
            type="button"
            aria-label={t("common.close")}
            onClick={onCancel}
          >
            <Icon name="close" size="1.25rem" />
          </button>
        </div>
        <label className="mt-4 block text-sm text-[#f4f0e8]">
          {isCreate
            ? t("projects.dialog.workingOnLabel")
            : t("projects.dialog.nameLabel")}
          <input
            className="mt-2 h-9 w-full rounded-md border border-transparent bg-[#555550] px-3 text-sm text-white outline-none focus:border-[#8d897f]"
            placeholder={t("projects.dialog.namePlaceholder")}
            autoFocus
            value={name}
            onChange={(event) => setName(event.target.value)}
          />
        </label>
        <label className="mt-4 block text-sm text-[#f4f0e8]">
          {isCreate
            ? t("projects.dialog.achieveLabel")
            : t("projects.dialog.descriptionLabel")}
          <textarea
            className="mt-2 min-h-[136px] w-full resize-none rounded-md border border-transparent bg-[#555550] px-3 py-3 text-sm text-white outline-none focus:border-[#8d897f] disabled:cursor-not-allowed disabled:opacity-60"
            placeholder={
              isCreate
                ? t("projects.dialog.descriptionPlaceholderCreate")
                : t("projects.dialog.descriptionPlaceholderEdit")
            }
            disabled={isCreate}
            value={description}
            onChange={(event) => setDescription(event.target.value)}
          />
        </label>
        {error !== "" && <p className="mt-3 text-sm text-[#d98278]">{error}</p>}
        <div className="mt-4 flex justify-end gap-2">
          <button
            className="rounded-md bg-[#5c5b56] px-3 py-2 text-sm font-medium text-white hover:bg-[#696861]"
            type="button"
            onClick={onCancel}
          >
            {t("common.cancel")}
          </button>
          <button
            className="rounded-md bg-white px-3 py-2 text-sm font-medium text-[#1d1d1b] disabled:opacity-50"
            type="submit"
            disabled={disabled || name.trim() === ""}
          >
            {isCreate ? t("projects.dialog.createButton") : t("common.save")}
          </button>
        </div>
      </form>
    </div>
  );
}
