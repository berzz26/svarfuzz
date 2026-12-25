import { Clock, Layers, Play, Youtube, HardDrive } from "lucide-react";
import { formatTime, type Lecture } from "../lib/api";

interface LectureLibraryProps {
  lectures: Lecture[];
  onSelect: (lecture: Lecture) => void;
}

function statusPill(status: Lecture["status"]) {
  switch (status) {
    case "ready":
      return "border-[#c8e4b0] bg-[#f2f8eb] text-[#385418]";
    case "ingesting":
    case "queued":
      return "border-[#f9bb9e] bg-[#feede6] text-[#a5460f]";
    default:
      return "border-[#f8d1c6] bg-[#fde7e2] text-[#a21913]";
  }
}

export function LectureLibrary({ lectures, onSelect }: LectureLibraryProps) {
  if (lectures.length === 0) {
    return (
      <div className="rounded-2xl border border-dashed border-[#cccccc] bg-white p-10 text-center">
        <p className="font-display text-2xl text-[#1f1f1f]">No lectures indexed yet</p>
        <p className="mt-2 text-sm text-[#666666]">
          Paste a YouTube lecture or upload a local .mp4 above to extract slides, run Sarvam Vision OCR, and build your vector index.
        </p>
      </div>
    );
  }

  return (
    <div className="grid gap-4 md:grid-cols-2 lg:grid-cols-3">
      {lectures.map((lec) => {
        const clickable = lec.status === "ready";
        return (
          <button
            key={lec.id}
            type="button"
            disabled={!clickable}
            onClick={() => clickable && onSelect(lec)}
            className="group flex flex-col justify-between rounded-2xl border border-[#e6e6e6] bg-white p-5 text-left transition hover:border-[#cccccc] hover:shadow-[0_12px_30px_-18px_rgba(20,20,20,0.18)] disabled:cursor-default disabled:opacity-80"
          >
            <div>
              <div className="mb-3 flex items-center justify-between gap-2">
                <span className="inline-flex items-center gap-1.5 rounded-full border border-[#e6e6e6] bg-[#f9f9f9] px-2.5 py-0.5 text-xs text-[#525252]">
                  {lec.source_type === "youtube" ? (
                    <Youtube className="h-3.5 w-3.5 text-[#e6651b]" />
                  ) : (
                    <HardDrive className="h-3.5 w-3.5 text-[#556adc]" />
                  )}
                  {lec.source_type === "youtube" ? "YouTube" : "Local MP4"}
                </span>
                <span className={`rounded-full border px-2.5 py-0.5 text-xs font-medium ${statusPill(lec.status)}`}>
                  {lec.status}
                </span>
              </div>

              <h3 className="font-display text-xl leading-snug text-[#1f1f1f] group-hover:text-[#0b0b0b]">
                {lec.title}
              </h3>

              {lec.error_msg && (
                <p className="mt-2 line-clamp-2 text-xs text-[#a21913]">{lec.error_msg}</p>
              )}
            </div>

            <div className="mt-5 flex items-center justify-between border-t border-[#f0f0f0] pt-3.5 text-xs text-[#666666]">
              <div className="flex items-center gap-3 font-mono-num">
                <span className="inline-flex items-center gap-1">
                  <Layers className="h-3.5 w-3.5" />
                  {lec.slide_count} slides
                </span>
                <span className="inline-flex items-center gap-1">
                  <Clock className="h-3.5 w-3.5" />
                  {formatTime(lec.duration_sec)}
                </span>
              </div>
              {clickable && (
                <span className="inline-flex items-center gap-1 font-medium text-[#1f1f1f]">
                  Open studio
                  <Play className="h-3.5 w-3.5 fill-current" />
                </span>
              )}
            </div>
          </button>
        );
      })}
    </div>
  );
}
