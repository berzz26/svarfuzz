import { useEffect, useRef, useState, type FormEvent } from "react";
import { ArrowLeft, Search, FileText, Languages, Mic, Play, Loader2 } from "lucide-react";
import {
  explainSlide,
  formatTime,
  listSlides,
  searchLecture,
  TUTOR_LANGUAGES,
  type ExplainResponse,
  type Lecture,
  type SearchResult,
  type Slide,
} from "../lib/api";
import { VoiceDrillPanel } from "./VoiceDrillPanel";

interface LectureStudioProps {
  lecture: Lecture;
  onBack: () => void;
}

type StudioTab = "notes" | "search" | "tutor" | "drill";

/** Renders basic OCR markdown (headings + fenced code blocks) safely without dangerouslySetInnerHTML. */
function SafeMarkdown({ text }: { text: string }) {
  if (!text.trim()) {
    return <p className="text-sm italic text-[#999999]">No slide text extracted for this frame.</p>;
  }
  const blocks = text.split(/(```[\s\S]*?```)/g);
  return (
    <div className="space-y-2.5 text-sm leading-relaxed text-[#2a2c33]">
      {blocks.map((block, i) => {
        if (block.startsWith("```") && block.endsWith("```")) {
          const inner = block.slice(3, -3).replace(/^[a-zA-Z0-9_-]+\n/, "");
          return (
            <pre
              key={i}
              className="overflow-x-auto rounded-xl border border-[#2a2c33]/10 bg-[#141414] p-3.5 font-mono text-xs text-[#f5f5f5]"
            >
              <code>{inner}</code>
            </pre>
          );
        }
        return (
          <div key={i} className="space-y-1.5">
            {block.split("\n").map((line, li) => {
              const trimmed = line.trim();
              if (!trimmed) return null;
              if (trimmed.startsWith("#")) {
                return (
                  <h4 key={li} className="font-display text-lg font-medium text-[#1f1f1f]">
                    {trimmed.replace(/^#+\s*/, "")}
                  </h4>
                );
              }
              return <p key={li}>{trimmed}</p>;
            })}
          </div>
        );
      })}
    </div>
  );
}

export function LectureStudio({ lecture, onBack }: LectureStudioProps) {
  const [slides, setSlides] = useState<Slide[]>([]);
  const [activeIdx, setActiveIdx] = useState(0);
  const [tab, setTab] = useState<StudioTab>("notes");
  const [loadingSlides, setLoadingSlides] = useState(true);

  // Search state
  const [query, setQuery] = useState("");
  const [searching, setSearching] = useState(false);
  const [searchResults, setSearchResults] = useState<SearchResult[]>([]);

  // Tutor state
  const [tutorLang, setTutorLang] = useState("hi-IN");
  const [explaining, setExplaining] = useState(false);
  const [explanation, setExplanation] = useState<ExplainResponse | null>(null);
  const [tutorError, setTutorError] = useState("");

  const videoRef = useRef<HTMLVideoElement>(null);

  useEffect(() => {
    setLoadingSlides(true);
    listSlides(lecture.id)
      .then((data) => {
        setSlides(data);
        setActiveIdx(0);
      })
      .finally(() => setLoadingSlides(false));
  }, [lecture.id]);

  const activeSlide = slides[activeIdx] ?? null;

  const jumpToSec = (sec: number) => {
    const v = videoRef.current;
    if (v) {
      v.currentTime = Math.max(0, sec);
      void v.play().catch(() => {});
    }
    const found = slides.findIndex((s) => sec >= s.start_sec && sec < s.end_sec);
    if (found >= 0) setActiveIdx(found);
  };

  const handleTimeUpdate = () => {
    const v = videoRef.current;
    if (!v || slides.length === 0) return;
    const t = v.currentTime;
    const found = slides.findIndex((s) => t >= s.start_sec && t < s.end_sec);
    if (found >= 0 && found !== activeIdx) {
      setActiveIdx(found);
    }
  };

  const handleSearch = async (e: FormEvent) => {
    e.preventDefault();
    if (!query.trim()) return;
    setSearching(true);
    try {
      const res = await searchLecture(lecture.id, query.trim(), 5);
      setSearchResults(res);
    } finally {
      setSearching(false);
    }
  };

  const handleExplain = async (langCode: string) => {
    if (!activeSlide) return;
    setTutorLang(langCode);
    setTutorError("");
    setExplaining(true);
    try {
      const res = await explainSlide(activeSlide.id, langCode);
      setExplanation(res);
    } catch (err) {
      setTutorError(err instanceof Error ? err.message : "Failed to explain slide.");
    } finally {
      setExplaining(false);
    }
  };

  return (
    <div className="space-y-5">
      <div className="flex flex-wrap items-center justify-between gap-3">
        <div className="flex items-center gap-3">
          <button
            type="button"
            onClick={onBack}
            className="inline-flex items-center gap-1.5 rounded-full border border-[#e6e6e6] bg-white px-3.5 py-1.5 text-sm text-[#3d3d3d] hover:border-[#cccccc]"
          >
            <ArrowLeft className="h-4 w-4" />
            Library
          </button>
          <div>
            <h1 className="font-display text-2xl leading-tight text-[#1f1f1f]">{lecture.title}</h1>
            <p className="font-mono-num text-xs text-[#666666]">
              {slides.length} scene-change slides · {formatTime(lecture.duration_sec)}
            </p>
          </div>
        </div>
      </div>

      {loadingSlides ? (
        <div className="flex h-64 items-center justify-center rounded-2xl border border-[#e6e6e6] bg-white">
          <Loader2 className="h-6 w-6 animate-spin text-[#6a88e2]" />
        </div>
      ) : (
        <div className="grid gap-5 lg:grid-cols-12">
          {/* Left Pane: Video Player + Clickable Slide Filmstrip */}
          <div className="space-y-4 lg:col-span-7">
            <div className="overflow-hidden rounded-2xl border border-[#e6e6e6] bg-[#141414] shadow-[0_16px_40px_-20px_rgba(20,20,20,0.28)]">
              <video
                ref={videoRef}
                controls
                onTimeUpdate={handleTimeUpdate}
                src={`/media/videos/${lecture.id}`}
                className="aspect-video w-full bg-black"
              />
            </div>

            <div className="rounded-2xl border border-[#e6e6e6] bg-white p-3.5">
              <div className="mb-2.5 flex items-center justify-between text-xs text-[#666666]">
                <span className="font-medium text-[#1f1f1f]">Extracted slide timeline</span>
                <span className="font-mono-num">Click any frame to seek</span>
              </div>
              <div className="flex gap-3 overflow-x-auto pb-1">
                {slides.map((s, idx) => {
                  const isActive = idx === activeIdx;
                  return (
                    <button
                      key={s.id}
                      type="button"
                      onClick={() => jumpToSec(s.start_sec)}
                      className={`group shrink-0 overflow-hidden rounded-xl border text-left transition ${
                        isActive
                          ? "border-[#e6651b] ring-2 ring-[#feede6]"
                          : "border-[#e6e6e6] hover:border-[#cccccc]"
                      }`}
                    >
                      <div className="relative h-20 w-36 bg-[#f5f5f5]">
                        <img
                          src={s.image_url}
                          alt={`Slide ${s.slide_index}`}
                          className="h-full w-full object-cover"
                        />
                        <span className="absolute bottom-1 right-1 rounded bg-[#141414]/80 px-1.5 py-0.5 font-mono-num text-[10px] text-white">
                          {formatTime(s.start_sec)}
                        </span>
                      </div>
                      <div className="bg-white px-2 py-1 text-[11px] font-medium text-[#3d3d3d]">
                        Slide {s.slide_index}
                      </div>
                    </button>
                  );
                })}
              </div>
            </div>
          </div>

          {/* Right Pane: Tabbed Studio Inspector */}
          <div className="flex flex-col rounded-2xl border border-[#e6e6e6] bg-white lg:col-span-5">
            <div className="flex border-b border-[#f0f0f0] p-1.5">
              {[
                { id: "notes" as const, label: "Slide OCR", icon: FileText },
                { id: "search" as const, label: "Search", icon: Search },
                { id: "tutor" as const, label: "Tutor", icon: Languages },
                { id: "drill" as const, label: "Voice Drill", icon: Mic },
              ].map((t) => {
                const Icon = t.icon;
                const active = tab === t.id;
                return (
                  <button
                    key={t.id}
                    type="button"
                    onClick={() => setTab(t.id)}
                    className={`flex flex-1 items-center justify-center gap-1.5 rounded-xl px-2.5 py-2 text-xs font-medium transition ${
                      active
                        ? "bg-[#f5f5f5] text-[#1f1f1f]"
                        : "text-[#666666] hover:text-[#1f1f1f]"
                    }`}
                  >
                    <Icon className="h-3.5 w-3.5" />
                    {t.label}
                  </button>
                );
              })}
            </div>

            <div className="flex-1 overflow-y-auto p-4">
              {tab === "notes" && activeSlide && (
                <div className="space-y-4">
                  <div className="flex items-center justify-between text-xs text-[#666666]">
                    <span className="font-mono-num font-medium text-[#1f1f1f]">
                      Slide {activeSlide.slide_index}
                    </span>
                    <span className="font-mono-num">
                      {formatTime(activeSlide.start_sec)} – {formatTime(activeSlide.end_sec)}
                    </span>
                  </div>

                  <div className="rounded-xl border border-[#f0f0f0] bg-[#fcfcfc] p-3.5">
                    <p className="mb-2 text-xs font-medium text-[#666666]">Sarvam Vision OCR</p>
                    <SafeMarkdown text={activeSlide.ocr_markdown} />
                  </div>

                  <div className="rounded-xl border border-[#f0f0f0] bg-[#fcfcfc] p-3.5">
                    <p className="mb-2 text-xs font-medium text-[#666666]">Aligned transcript (Saaras v4)</p>
                    <p className="text-sm leading-relaxed text-[#3d3d3d]">
                      {activeSlide.transcript_text || "No spoken transcript detected for this slide window."}
                    </p>
                  </div>
                </div>
              )}

              {tab === "search" && (
                <div className="space-y-4">
                  <form onSubmit={handleSearch} className="flex gap-2">
                    <input
                      type="text"
                      value={query}
                      onChange={(e) => setQuery(e.target.value)}
                      placeholder="Ask about code, diagrams, or concepts..."
                      className="flex-1 rounded-xl border border-[#e6e6e6] bg-[#fcfcfc] px-3.5 py-2 text-sm text-[#1f1f1f] placeholder:text-[#999999] focus:border-[#6a88e2] focus:outline-none"
                    />
                    <button
                      type="submit"
                      disabled={searching}
                      className="inline-flex items-center gap-1.5 rounded-full bg-[#141414] px-4 py-2 text-xs font-medium text-white disabled:opacity-60"
                    >
                      {searching ? <Loader2 className="h-3.5 w-3.5 animate-spin" /> : <Search className="h-3.5 w-3.5" />}
                      Find
                    </button>
                  </form>

                  <div className="space-y-2.5">
                    {searchResults.map((res) => (
                      <div
                        key={res.id}
                        className="flex gap-3 rounded-xl border border-[#e6e6e6] bg-[#fcfcfc] p-2.5"
                      >
                        <img
                          src={res.image_url}
                          alt={`Slide ${res.slide_index}`}
                          className="h-16 w-24 shrink-0 rounded-lg object-cover"
                        />
                        <div className="min-w-0 flex-1">
                          <div className="flex items-center justify-between gap-2">
                            <span className="font-mono-num text-xs font-semibold text-[#1f1f1f]">
                              Slide {res.slide_index} · {formatTime(res.start_sec)}
                            </span>
                            <span className="rounded-full border border-[#d2dff9] bg-[#e8effc] px-2 py-0.5 font-mono-num text-[10px] text-[#212191]">
                              {(res.similarity * 100).toFixed(1)}%
                            </span>
                          </div>
                          <p className="mt-1 line-clamp-2 text-xs text-[#525252]">
                            {res.ocr_markdown || res.transcript_text}
                          </p>
                          <button
                            type="button"
                            onClick={() => jumpToSec(res.start_sec)}
                            className="mt-1.5 inline-flex items-center gap-1 text-xs font-medium text-[#e6651b] hover:underline"
                          >
                            <Play className="h-3 w-3 fill-current" />
                            Jump to {formatTime(res.start_sec)}
                          </button>
                        </div>
                      </div>
                    ))}
                  </div>
                </div>
              )}

              {tab === "tutor" && activeSlide && (
                <div className="space-y-4">
                  <p className="text-xs text-[#666666]">
                    Explain <strong className="text-[#1f1f1f]">Slide {activeSlide.slide_index}</strong> in code-mixed Indian languages (preserving English technical terms).
                  </p>
                  <div className="flex flex-wrap gap-1.5">
                    {TUTOR_LANGUAGES.map((l) => (
                      <button
                        key={l.code}
                        type="button"
                        disabled={explaining}
                        onClick={() => handleExplain(l.code)}
                        className={`rounded-full border px-3 py-1.5 text-xs font-medium transition ${
                          tutorLang === l.code && explanation
                            ? "border-[#141414] bg-[#141414] text-white"
                            : "border-[#e6e6e6] bg-[#fcfcfc] text-[#3d3d3d] hover:border-[#6a88e2]"
                        }`}
                      >
                        {l.label}
                      </button>
                    ))}
                  </div>

                  {explaining && (
                    <div className="flex items-center gap-2 rounded-xl border border-[#e6e6e6] bg-[#fcfcfc] p-4 text-sm text-[#525252]">
                      <Loader2 className="h-4 w-4 animate-spin text-[#e6651b]" />
                      Generating explanation with Sarvam 105B + Bulbul audio...
                    </div>
                  )}

                  {tutorError && (
                    <div className="rounded-xl border border-[#f8d1c6] bg-[#fde7e2]/70 px-3 py-2 text-xs text-[#a21913]">
                      {tutorError}
                    </div>
                  )}

                  {explanation && !explaining && (
                    <div className="rounded-xl border border-[#e6e6e6] bg-[#fcfcfc] p-4">
                      <div className="mb-2 flex items-center justify-between text-xs text-[#666666]">
                        <span>Sarvam 105B · Bulbul v4 Flash</span>
                        {explanation.cached && (
                          <span className="rounded-full border border-[#c8e4b0] bg-[#f2f8eb] px-2 py-0.5 text-[10px] text-[#385418]">
                            cached
                          </span>
                        )}
                      </div>
                      <p className="text-sm leading-relaxed text-[#1f1f1f]">{explanation.explanation_text}</p>
                      {explanation.audio_url && (
                        <audio controls src={explanation.audio_url} className="mt-3 h-9 w-full" />
                      )}
                    </div>
                  )}
                </div>
              )}

              {tab === "drill" && activeSlide && (
                <VoiceDrillPanel
                  lectureId={lecture.id}
                  activeSlideId={activeSlide.id}
                  onJumpTo={jumpToSec}
                />
              )}
            </div>
          </div>
        </div>
      )}
    </div>
  );
}
