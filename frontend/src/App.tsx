import { useCallback, useEffect, useState } from "react";
import { motion } from "framer-motion";
import { checkHealth, getLecture, listLectures, type Lecture } from "./lib/api";
import { GlyphWaveCanvas } from "./components/GlyphWaveCanvas";
import { IngestBar } from "./components/IngestBar";
import { LectureLibrary } from "./components/LectureLibrary";
import { LectureStudio } from "./components/LectureStudio";

function FourPointStar() {
  return (
    <svg width="16" height="16" viewBox="0 0 24 24" fill="none" aria-hidden="true">
      <path
        d="M12 2L14.6 9.4L22 12L14.6 14.6L12 22L9.4 14.6L2 12L9.4 9.4L12 2Z"
        fill="#556adc"
      />
    </svg>
  );
}

export default function App() {
  const [lectures, setLectures] = useState<Lecture[]>([]);
  const [activeLecture, setActiveLecture] = useState<Lecture | null>(null);
  const [apiOnline, setApiOnline] = useState<boolean | null>(null);

  const refreshLectures = useCallback(async () => {
    try {
      const data = await listLectures();
      setLectures(data);
    } catch {
      // handled gracefully by online indicator
    }
  }, []);

  useEffect(() => {
    void checkHealth().then(setApiOnline);
    void refreshLectures();
  }, [refreshLectures]);

  const handleIngestComplete = async (lectureId: string) => {
    await refreshLectures();
    try {
      const lec = await getLecture(lectureId);
      setActiveLecture(lec);
    } catch {
      // stay on library
    }
  };

  return (
    <div className="min-h-screen bg-[#fcfcfc] text-[#1f1f1f]">
      {/* Fixed torana-design Top Navigation */}
      <header className="sticky top-0 z-50 border-b border-[#e6e6e6] bg-[#fcfcfc]/90 backdrop-blur-md">
        <div className="mx-auto flex h-16 w-[92%] max-w-[1380px] items-center justify-between gap-4">
          <button
            type="button"
            onClick={() => setActiveLecture(null)}
            className="flex items-center gap-2 text-left"
          >
            <FourPointStar />
            <span className="font-display text-2xl tracking-tight text-[#1f1f1f]">svarfuzz</span>
          </button>

          <div className="flex items-center gap-3 text-xs">
            <span className="hidden text-[#666666] sm:inline">
              Slide-Aware Technical Lecture Drill Engine
            </span>
            <span
              className={`inline-flex items-center gap-1.5 rounded-full border px-2.5 py-1 font-mono-num ${
                apiOnline
                  ? "border-[#c8e4b0] bg-[#f2f8eb] text-[#385418]"
                  : "border-[#f8d1c6] bg-[#fde7e2] text-[#a21913]"
              }`}
            >
              <span
                className={`h-1.5 w-1.5 rounded-full ${apiOnline ? "bg-[#6ea335]" : "bg-[#b81514]"}`}
              />
              {apiOnline ? "API online" : apiOnline === false ? "API offline" : "Checking"}
            </span>
          </div>
        </div>
      </header>

      <main className="mx-auto w-[92%] max-w-[1380px] pb-20 pt-8">
        {activeLecture ? (
          <LectureStudio lecture={activeLecture} onBack={() => setActiveLecture(null)} />
        ) : (
          <div className="space-y-12">
            {/* Editorial Hero with torana-design GlyphWaveCanvas backdrop */}
            <section className="relative overflow-hidden rounded-3xl border border-[#f0f0f0] bg-white px-6 py-12 md:px-12 md:py-16">
              <GlyphWaveCanvas className="absolute inset-0 h-full w-full" />
              <div
                aria-hidden="true"
                className="pointer-events-none absolute -bottom-28 left-1/2 h-56 w-[75%] -translate-x-1/2 rounded-full opacity-25 blur-3xl"
                style={{
                  background: "linear-gradient(90deg, #f9730c 0%, #ffb053 45%, #6a88e2 100%)",
                }}
              />

              <motion.div
                initial={{ opacity: 0, y: 12 }}
                animate={{ opacity: 1, y: 0 }}
                transition={{ duration: 0.65, ease: [0.16, 1, 0.3, 1] }}
                className="relative z-10 max-w-3xl"
              >
                <h1 className="font-display text-4xl leading-[1.06] tracking-tight text-[#1f1f1f] md:text-6xl">
                  Study technical lectures by slide, voice, and calibrated recall.
                </h1>
                <p className="mt-4 max-w-2xl text-base leading-relaxed text-[#525252] md:text-lg">
                  Extract only changed slides with FFmpeg, parse code and equations via Sarvam Vision,
                  search timestamps in pgvector, and drill aloud in Hinglish or Gujlish with Sarvam Prism scoring.
                </p>
              </motion.div>
            </section>

            {/* Live SSE Ingestion Bar */}
            <section>
              <IngestBar onIngestComplete={handleIngestComplete} />
            </section>

            {/* Indexed Lectures Library */}
            <section className="space-y-4">
              <div className="flex items-end justify-between gap-2">
                <h2 className="font-display text-3xl tracking-[-0.02em] text-[#1f1f1f]">
                  Lecture library
                </h2>
                <span className="font-mono-num text-xs text-[#666666]">
                  {lectures.length} lecture{lectures.length === 1 ? "" : "s"}
                </span>
              </div>
              <LectureLibrary lectures={lectures} onSelect={setActiveLecture} />
            </section>
          </div>
        )}
      </main>
    </div>
  );
}
