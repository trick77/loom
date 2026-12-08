import { useTranslation } from "react-i18next";

import type { Project, Thread } from "../api";
import { Icon } from "../chat/Icon";
import { useEscapeKey } from "../chat/useEscapeKey";

export function ProjectPickerDialog({
  threads,
  projects,
  error,
  disabled,
  onCancel,
  onSelect,
}: {
  threads: Thread[];
  projects: Project[];
  error: string;
  disabled: boolean;
  onCancel(): void;
  onSelect(project: Project): void;
}) {
  useEscapeKey(onCancel);
  const { t } = useTranslation();
  const title =
    threads.length === 1
      ? t("projects.picker.addTitle")
      : t("projects.picker.moveTitle");
  const subtitle =
    threads.length === 1
      ? (threads[0]?.title ?? "")
      : t("projects.picker.selectedCount", { count: threads.length });

  return (
    <div className="fixed inset-0 z-50 grid place-items-center bg-[rgba(0,0,0,0.5)] px-4 backdrop-blur-[2px] ui-scrim-in">
      <section
        aria-label={title}
        className="w-full max-w-[460px] rounded-[10px] border border-[#55524b] bg-[#383834] p-5 shadow-[0_24px_60px_rgba(0,0,0,0.45)] ui-dialog-in"
        role="dialog"
      >
        <div className="flex items-center justify-between gap-4">
          <h2 className="font-sans text-[20px] font-semibold text-[#f4f0e8]">
            {title}
          </h2>
          <button
            className="leading-none text-[#d5d2c9] hover:text-white"
            type="button"
            aria-label={t("common.close")}
            onClick={onCancel}
          >
            <Icon name="close" size="1.5rem" />
          </button>
        </div>
        <p className="mt-2 truncate text-sm text-[#aaa79e]">{subtitle}</p>
        <div className="mt-4 max-h-[260px] overflow-y-auto">
          {projects.length === 0 ? (
            <p className="py-6 text-center text-sm text-[#807d74]">
              {t("projects.picker.empty")}
            </p>
          ) : (
            projects.map((project) => (
              <button
                key={project.id}
                aria-label={project.name}
                className="flex w-full flex-col rounded-md px-3 py-2 text-left hover:bg-[#2a2a28] disabled:opacity-50"
                type="button"
                disabled={disabled}
                onClick={() => onSelect(project)}
              >
                <span className="text-sm text-[#f4f0e8]">{project.name}</span>
                {project.description !== "" && (
                  <span className="mt-1 truncate text-xs text-[#aaa79e]">
                    {project.description}
                  </span>
                )}
              </button>
            ))
          )}
        </div>
        {error !== "" && <p className="mt-3 text-sm text-[#d98278]">{error}</p>}
      </section>
    </div>
  );
}
