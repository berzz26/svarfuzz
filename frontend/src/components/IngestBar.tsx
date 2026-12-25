import { useState, useRef, type FormEvent } from "react";
import { motion } from "framer-motion";
import { Youtube, Upload, Loader2, CheckCircle2, AlertCircle } from "lucide-react";
import {
  ingestYouTube,
  ingestUpload,
  subscribeEvents,
  TUTOR_LANGUAGES,
  type ProgressEvent,
} from "../lib/api";

interface IngestBarProps {
  onIngestComplete: (lectureId: string) => void;
}

const STAGE_ORDER = ["queued", "download", "slides", "vision", "stt", "embed", "ready"];

export function IngestBar({ onIngestComplete }: IngestBarProps) {
  const [mode, setMode] = useState<"youtube" | "upload">("youtube");
  const [youtubeUrl, setYoutubeUrl] = useState("");
  const [title, setTitle] = useState("");
  const [language, setLanguage] = useState("en-IN");
  const [file, setFile] = useState<File | null>(null);
  const [submitting, setSubmitting] = useState(false);
  const [progress, setProgress] = useState<ProgressEvent | null>(null);
  const [error, setError] = useState("");
  const unsubRef = useRef<(() => void) | null>(null);

  const handleSubmit = async (e: FormEvent) => {
    e.preventDefault();
    setError("");

    if (mode === "youtube" && !youtubeUrl.trim()) {
      setError("Paste a YouTube lecture URL first.");
      return;
    }
    if (mode === "upload" && !file) {
      setError("Choose a local .mp4, .webm, or .mkv lecture file.");
      return;
    }

    if (unsubRef.current) {
      unsubRef.current();
      unsubRef.current = null;
    }

    setSubmitting(true);
    setProgress({
      lecture_id: "",
      stage: "queued",
      percent: 4,
      message: "Starting lecture pipeline...",
    });

    try {
      const resp =
        mode === "youtube"
          ? await ingestYouTube(youtubeUrl.trim(), title.trim(), language)
          : await ingestUpload(file!, title.trim(), language);

      unsubRef.current = subscribeEvents(
        resp.lecture_id,
        (ev) => {
          setProgress(ev);
          if (ev.stage === "ready") {
            setSubmitting(false);
            setYoutubeUrl("");
            setTitle("");
            setFile(null);
            onIngestComplete(resp.lecture_id);
          } else if (ev.stage === "failed") {
            setSubmitting(false);
            setError(ev.message || "Ingestion failed.");
          }
        },
        () => {
          setSubmitting(false);
        },
      );
    } catch (err) {
      setSubmitting(false);
      setProgress(null);
      setError(err instanceof Error ? err.message : "Failed to start ingestion.");
    }
  };

  return (
    <div className="relative overflow-hidden rounded-2xl border border-[#e6e6e6] bg-white p-6 shadow-[0_8px_30px_-16px_rgba(20,20,20,0.08)]">
      {/* Subtle saffron-to-periwinkle atmospheric top glow */}
      <div
        aria-hidden="true"
        className="pointer-events-none absolute -top-24 left-0 right-0 h-40 opacity-35 blur-3xl"
        style={{
          background:
            "linear-gradient(90deg, rgba(249,115,12,0.45) 0%, rgba(255,176,83,0.3) 45%, rgba(106,136,226,0.45) 100%)",
        }}
      />

      <div className="relative z-10">
        <div className="mb-4 flex flex-wrap items-center justify-between gap-3">
          <div className="inline-flex rounded-full border border-[#e6e6e6] bg-[#f5f5f5] p-1">
            <button
              type="button"
              onClick={() => setMode("youtube")}
              className={`inline-flex items-center gap-1.5 rounded-full px-3.5 py-1.5 text-sm font-medium transition ${
                mode === "youtube"
                  ? "bg-white text-[#1f1f1f] shadow-sm"
                  : "text-[#666666] hover:text-[#1f1f1f]"
              }`}
            >
              <Youtube className="h-4 w-4 text-[#e6651b]" />
              YouTube URL
            </button>
            <button
              type="button"
              onClick={() => setMode("upload")}
              className={`inline-flex items-center gap-1.5 rounded-full px-3.5 py-1.5 text-sm font-medium transition ${
                mode === "upload"
                  ? "bg-white text-[#1f1f1f] shadow-sm"
                  : "text-[#666666] hover:text-[#1f1f1f]"
              }`}
            >
              <Upload className="h-4 w-4 text-[#556adc]" />
              Upload .mp4
            </button>
          </div>

          <span className="font-mono-num text-xs text-[#666666]">
            Scene-change slides batched into 1 PDF for Sarvam Vision
          </span>
        </div>

        <form onSubmit={handleSubmit} className="grid gap-3 md:grid-cols-12">
          {mode === "youtube" ? (
            <input
              type="url"
              value={youtubeUrl}
              onChange={(e) => setYoutubeUrl(e.target.value)}
              placeholder="https://www.youtube.com/watch?v=..."
              disabled={submitting}
              className="rounded-xl border border-[#e6e6e6] bg-[#fcfcfc] px-4 py-2.5 text-sm text-[#1f1f1f] placeholder:text-[#999999] focus:border-[#6a88e2] focus:outline-none md:col-span-5"
            />
          ) : (
            <label className="flex cursor-pointer items-center gap-2 rounded-xl border border-dashed border-[#cccccc] bg-[#fcfcfc] px-4 py-2.5 text-sm text-[#525252] hover:border-[#6a88e2] md:col-span-5">
              <Upload className="h-4 w-4 shrink-0 text-[#556adc]" />
              <span className="truncate">{file ? file.name : "Select .mp4, .webm, or .mkv lecture"}</span>
              <input
                type="file"
                accept=".mp4,.webm,.mkv,.mov,video/*"
                disabled={submitting}
                onChange={(e) => setFile(e.target.files?.[0] ?? null)}
                className="sr-only"
              />
            </label>
          )}

          <input
            type="text"
            value={title}
            onChange={(e) => setTitle(e.target.value)}
            placeholder="Lecture title (optional)"
            disabled={submitting}
            className="rounded-xl border border-[#e6e6e6] bg-[#fcfcfc] px-4 py-2.5 text-sm text-[#1f1f1f] placeholder:text-[#999999] focus:border-[#6a88e2] focus:outline-none md:col-span-3"
          />

          <select
            value={language}
            onChange={(e) => setLanguage(e.target.value)}
            disabled={submitting}
            aria-label="Lecture language"
            className="rounded-xl border border-[#e6e6e6] bg-[#fcfcfc] px-3 py-2.5 text-sm text-[#1f1f1f] focus:border-[#6a88e2] focus:outline-none md:col-span-2"
          >
            {TUTOR_LANGUAGES.map((l) => (
              <option key={l.code} value={l.code}>
                {l.label}
              </option>
            ))}
          </select>

          <button
            type="submit"
            disabled={submitting}
            className="inline-flex items-center justify-center gap-2 rounded-full bg-[#141414] px-5 py-2.5 text-sm font-medium text-white shadow-[inset_0_1px_0_rgba(255,255,255,0.32)] transition hover:bg-[#2a2c33] disabled:opacity-60 md:col-span-2"
          >
            {submitting ? (
              <>
                <Loader2 className="h-4 w-4 animate-spin" />
                Indexing
              </>
            ) : (
              "Ingest lecture"
            )}
          </button>
        </form>

        {error && (
          <div className="mt-3 flex items-center gap-2 rounded-xl border border-[#f8d1c6] bg-[#fde7e2]/70 px-3.5 py-2 text-sm text-[#a21913]">
            <AlertCircle className="h-4 w-4 shrink-0" />
            <span>{error}</span>
          </div>
        )}

        {progress && (
          <div className="mt-4 rounded-xl border border-[#e6e6e6] bg-[#fcfcfc] p-3.5">
            <div className="mb-2 flex items-center justify-between gap-2 text-xs">
              <div className="flex items-center gap-2 font-medium text-[#1f1f1f]">
                {progress.stage === "ready" ? (
                  <CheckCircle2 className="h-4 w-4 text-[#496d21]" />
                ) : progress.stage === "failed" ? (
                  <AlertCircle className="h-4 w-4 text-[#b81514]" />
                ) : (
                  <Loader2 className="h-4 w-4 animate-spin text-[#e6651b]" />
                )}
                <span>{progress.message}</span>
              </div>
              <span className="font-mono-num text-[#666666]">{progress.percent}%</span>
            </div>

            <div className="h-2 overflow-hidden rounded-full bg-[#f0f0f0]">
              <motion.div
                initial={{ width: 0 }}
                animate={{ width: `${Math.max(4, progress.percent)}%` }}
                transition={{ duration: 0.4, ease: [0.16, 1, 0.3, 1] }}
                className="h-full rounded-full"
                style={{
                  background:
                    progress.stage === "ready"
                      ? "#6ea335"
                      : progress.stage === "failed"
                        ? "#b81514"
                        : "linear-gradient(90deg, #f38858 0%, #6a88e2 100%)",
                }}
              />
            </div>

            <div className="mt-2 flex flex-wrap gap-2">
              {STAGE_ORDER.map((stage) => {
                const curIdx = STAGE_ORDER.indexOf(
                  progress.stage.startsWith("vision")
                    ? "vision"
                    : progress.stage.startsWith("embed")
                      ? "embed"
                      : progress.stage,
                );
                const stageIdx = STAGE_ORDER.indexOf(stage);
                const done = curIdx > stageIdx || progress.stage === "ready";
                const active = curIdx === stageIdx && progress.stage !== "ready";
                return (
                  <span
                    key={stage}
                    className={`rounded-full border px-2 py-0.5 font-mono-num text-[11px] ${
                      done
                        ? "border-[#c8e4b0] bg-[#f2f8eb] text-[#385418]"
                        : active
                          ? "border-[#f9bb9e] bg-[#feede6] text-[#a5460f]"
                          : "border-[#e6e6e6] bg-white text-[#999999]"
                    }`}
                  >
                    {stage}
                  </span>
                );
              })}
            </div>
          </div>
        )}
      </div>
    </div>
  );
}
