import { useEffect, useRef, useState } from "react";
import { motion } from "framer-motion";
import { Mic, Square, Sparkles, Loader2, Play, RotateCcw, Send } from "lucide-react";
import {
  evaluateDrillAudio,
  evaluateDrillText,
  formatTime,
  generateDrillQuestion,
  listDrillAttempts,
  TUTOR_LANGUAGES,
  type DrillAttempt,
  type DrillEvaluation,
  type DrillQuestion,
} from "../lib/api";

interface VoiceDrillPanelProps {
  lectureId: string;
  activeSlideId: number;
  onJumpTo: (sec: number) => void;
}

const VERDICT_STYLE: Record<string, string> = {
  mastered: "border-[#c8e4b0] bg-[#f2f8eb] text-[#385418]",
  partial: "border-[#f9bb9e] bg-[#feede6] text-[#a5460f]",
  missed: "border-[#f8d1c6] bg-[#fde7e2] text-[#a21913]",
};

export function VoiceDrillPanel({ lectureId, activeSlideId, onJumpTo }: VoiceDrillPanelProps) {
  const [lang, setLang] = useState("hi-IN");
  const [loadingQ, setLoadingQ] = useState(false);
  const [question, setQuestion] = useState<DrillQuestion | null>(null);
  const [answerText, setAnswerText] = useState("");
  const [grading, setGrading] = useState(false);
  const [evaluation, setEvaluation] = useState<DrillEvaluation | null>(null);
  const [attempts, setAttempts] = useState<DrillAttempt[]>([]);
  const [recording, setRecording] = useState(false);
  const [error, setError] = useState("");
  const recorderRef = useRef<MediaRecorder | null>(null);
  const chunksRef = useRef<Blob[]>([]);

  useEffect(() => {
    listDrillAttempts(lectureId)
      .then(setAttempts)
      .catch(() => {});
  }, [lectureId]);

  const handleGenerate = async () => {
    setError("");
    setEvaluation(null);
    setAnswerText("");
    setLoadingQ(true);
    try {
      const q = await generateDrillQuestion(lectureId, activeSlideId, lang);
      setQuestion(q);
    } catch (err) {
      setError(err instanceof Error ? err.message : "Failed to generate question.");
    } finally {
      setLoadingQ(false);
    }
  };

  const handleGradeText = async () => {
    if (!question || !answerText.trim()) return;
    setError("");
    setGrading(true);
    try {
      const res = await evaluateDrillText({
        slide_id: question.slide_id,
        question: question.question,
        expected_points: question.expected_points,
        answer_text: answerText.trim(),
        language: lang,
      });
      setEvaluation(res);
      listDrillAttempts(lectureId).then(setAttempts).catch(() => {});
    } catch (err) {
      setError(err instanceof Error ? err.message : "Evaluation failed.");
    } finally {
      setGrading(false);
    }
  };

  const toggleRecording = async () => {
    setError("");
    if (recording) {
      recorderRef.current?.stop();
      setRecording(false);
      return;
    }

    if (!navigator.mediaDevices?.getUserMedia || typeof MediaRecorder === "undefined") {
      setError("Microphone recording needs HTTPS or localhost. Type your answer below instead.");
      return;
    }

    try {
      const stream = await navigator.mediaDevices.getUserMedia({ audio: true });
      const rec = new MediaRecorder(stream);
      chunksRef.current = [];
      rec.ondataavailable = (ev) => {
        if (ev.data.size > 0) chunksRef.current.push(ev.data);
      };
      rec.onstop = async () => {
        stream.getTracks().forEach((t) => t.stop());
        if (!question) return;
        const blob = new Blob(chunksRef.current, { type: "audio/webm" });
        if (blob.size === 0) return;
        setGrading(true);
        try {
          const res = await evaluateDrillAudio({
            slide_id: question.slide_id,
            question: question.question,
            expected_points: question.expected_points,
            language: lang,
            audioBlob: blob,
          });
          setEvaluation(res);
          listDrillAttempts(lectureId).then(setAttempts).catch(() => {});
        } catch (err) {
          setError(err instanceof Error ? err.message : "Voice evaluation failed.");
        } finally {
          setGrading(false);
        }
      };
      recorderRef.current = rec;
      rec.start();
      setRecording(true);
    } catch {
      setError("Microphone permission denied. You can type your recall answer below.");
    }
  };

  const probs = evaluation?.probabilities ?? {};
  const masteredPct = Math.round((probs.mastered ?? 0) * 1000) / 10;
  const partialPct = Math.round((probs.partial ?? 0) * 1000) / 10;
  const missedPct = Math.round((probs.missed ?? 0) * 1000) / 10;
  const reviewPct = Math.round((evaluation?.needs_review_prob ?? 0) * 1000) / 10;

  return (
    <div className="space-y-4">
      <div className="flex flex-wrap items-center justify-between gap-2">
        <div className="flex flex-wrap gap-1.5">
          {TUTOR_LANGUAGES.map((l) => (
            <button
              key={l.code}
              type="button"
              onClick={() => setLang(l.code)}
              className={`rounded-full border px-2.5 py-1 text-xs font-medium transition ${
                lang === l.code
                  ? "border-[#141414] bg-[#141414] text-white"
                  : "border-[#e6e6e6] bg-[#fcfcfc] text-[#525252] hover:border-[#cccccc]"
              }`}
            >
              {l.label}
            </button>
          ))}
        </div>

        <button
          type="button"
          onClick={handleGenerate}
          disabled={loadingQ}
          className="inline-flex items-center gap-1.5 rounded-full bg-[#141414] px-4 py-1.5 text-xs font-medium text-white shadow-[inset_0_1px_0_rgba(255,255,255,0.3)] transition hover:bg-[#2a2c33] disabled:opacity-60"
        >
          {loadingQ ? <Loader2 className="h-3.5 w-3.5 animate-spin" /> : <Sparkles className="h-3.5 w-3.5" />}
          {question ? "New question" : "Generate question"}
        </button>
      </div>

      {error && (
        <div className="rounded-xl border border-[#f8d1c6] bg-[#fde7e2]/70 px-3 py-2 text-xs text-[#a21913]">
          {error}
        </div>
      )}

      {!question ? (
        <div className="rounded-xl border border-dashed border-[#cccccc] bg-[#fcfcfc] p-6 text-center">
          <div className="relative mx-auto mb-3 flex h-20 w-20 items-center justify-center">
            <div
              className="absolute inset-0 rounded-full opacity-80"
              style={{
                background: "radial-gradient(circle at 35% 30%, #feede6 0%, #ee7944 48%, #a5460f 100%)",
                boxShadow: "0 12px 24px -8px rgba(233,108,47,0.35), inset 0 -6px 14px rgba(0,0,0,0.22)",
              }}
            />
            <div className="relative h-6 w-10 -rotate-12 -translate-y-4 -translate-x-2 rounded-full bg-white/45 blur-[2px]" />
            <Mic className="relative z-10 -ml-10 h-6 w-6 text-white" />
          </div>
          <p className="font-display text-lg text-[#1f1f1f]">Active recall scored by Sarvam Prism</p>
          <p className="mt-1 text-xs text-[#666666]">
            Generate a question for this slide, answer by voice or text, and see calibrated Mastered / Partial / Missed probabilities.
          </p>
        </div>
      ) : (
        <div className="space-y-4">
          <div className="rounded-xl border border-[#e6e6e6] bg-[#fcfcfc] p-4">
            <div className="mb-2 flex items-center justify-between text-xs text-[#666666]">
              <span className="font-mono-num">
                Slide {question.slide_index} · {formatTime(question.start_sec)}
              </span>
              <button
                type="button"
                onClick={() => onJumpTo(question.start_sec)}
                className="inline-flex items-center gap-1 text-[#556adc] hover:underline"
              >
                <Play className="h-3 w-3 fill-current" />
                Peek slide
              </button>
            </div>
            <p className="font-display text-lg leading-snug text-[#1f1f1f]">{question.question}</p>
            {question.question_audio_url && (
              <audio controls src={question.question_audio_url} className="mt-3 h-9 w-full" />
            )}
          </div>

          {/* Voice Recorder Orb (adapted from torana-design GlossyVoiceOrbs) */}
          <div className="flex flex-col items-center gap-3 rounded-xl border border-[#e6e6e6] bg-white p-4">
            <div className="relative flex h-24 w-24 items-center justify-center">
              <div className="pointer-events-none absolute inset-0 rounded-full border border-dashed border-[#cccccc]" />
              {recording && (
                <motion.div
                  initial={{ scale: 0.9, opacity: 0.6 }}
                  animate={{ scale: 1.35, opacity: 0 }}
                  transition={{ duration: 1.2, repeat: Infinity, ease: "easeOut" }}
                  className="pointer-events-none absolute inset-2 rounded-full bg-[#e6651b]/30"
                />
              )}
              <motion.button
                type="button"
                onClick={toggleRecording}
                disabled={grading}
                whileTap={{ scale: 0.95 }}
                aria-label={recording ? "Stop recording" : "Start voice answer"}
                className="relative z-10 flex h-16 w-16 items-center justify-center rounded-full text-white shadow-[0_14px_28px_-10px_rgba(20,20,20,0.4),inset_0_1px_0_rgba(255,255,255,0.45)] transition disabled:opacity-60"
                style={{
                  background: recording
                    ? "radial-gradient(circle at 35% 30%, #f8d1c6 0%, #b81514 55%, #52170e 100%)"
                    : "radial-gradient(circle at 35% 30%, #feede6 0%, #ee7944 50%, #a5460f 100%)",
                }}
              >
                {recording ? <Square className="h-5 w-5 fill-current" /> : <Mic className="h-6 w-6" />}
              </motion.button>
            </div>
            <p className="text-xs text-[#666666]">
              {recording
                ? "Listening... click to stop & grade with Saaras v4 + Prism"
                : "Click orb to answer by voice, or type below"}
            </p>

            <div className="flex w-full gap-2">
              <input
                type="text"
                value={answerText}
                onChange={(e) => setAnswerText(e.target.value)}
                onKeyDown={(e) => e.key === "Enter" && handleGradeText()}
                placeholder="Type your recall answer (English or Hinglish)..."
                disabled={grading || recording}
                className="flex-1 rounded-xl border border-[#e6e6e6] bg-[#fcfcfc] px-3.5 py-2 text-sm text-[#1f1f1f] placeholder:text-[#999999] focus:border-[#6a88e2] focus:outline-none"
              />
              <button
                type="button"
                onClick={handleGradeText}
                disabled={grading || recording || !answerText.trim()}
                className="inline-flex items-center gap-1.5 rounded-full bg-[#141414] px-4 py-2 text-xs font-medium text-white disabled:opacity-50"
              >
                {grading ? <Loader2 className="h-3.5 w-3.5 animate-spin" /> : <Send className="h-3.5 w-3.5" />}
                Grade
              </button>
            </div>
          </div>

          {evaluation && (
            <motion.div
              initial={{ opacity: 0, y: 8 }}
              animate={{ opacity: 1, y: 0 }}
              transition={{ duration: 0.35, ease: [0.16, 1, 0.3, 1] }}
              className="rounded-xl border border-[#e6e6e6] bg-[#fcfcfc] p-4"
            >
              <div className="mb-3 flex flex-wrap items-center justify-between gap-2">
                <div className="flex items-center gap-2">
                  <span
                    className={`rounded-full border px-2.5 py-0.5 text-xs font-semibold capitalize ${
                      VERDICT_STYLE[evaluation.verdict] ?? "border-[#e6e6e6] bg-white text-[#1f1f1f]"
                    }`}
                  >
                    {evaluation.verdict}
                  </span>
                  <span className="font-mono-num text-xs text-[#666666]">
                    Confidence {Math.round(evaluation.confidence * 100)}%
                  </span>
                </div>
                <span className="font-mono-num text-[11px] text-[#666666]">
                  Prism {evaluation.prism_latency_ms}ms
                </span>
              </div>

              <div className="space-y-2">
                {[
                  { label: "Mastered", pct: masteredPct, color: "#6ea335" },
                  { label: "Partial", pct: partialPct, color: "#ee7944" },
                  { label: "Missed", pct: missedPct, color: "#b81514" },
                ].map((bar) => (
                  <div key={bar.label} className="space-y-1">
                    <div className="flex justify-between text-xs">
                      <span className="text-[#3d3d3d]">{bar.label}</span>
                      <span className="font-mono-num text-[#666666]">{bar.pct.toFixed(1)}%</span>
                    </div>
                    <div className="h-2 overflow-hidden rounded-full bg-[#e6e6e6]">
                      <motion.div
                        initial={{ width: 0 }}
                        animate={{ width: `${Math.max(1, bar.pct)}%` }}
                        transition={{ duration: 0.55, ease: [0.16, 1, 0.3, 1] }}
                        className="h-full rounded-full"
                        style={{ backgroundColor: bar.color }}
                      />
                    </div>
                  </div>
                ))}
              </div>

              <p className="mt-3 text-xs text-[#525252]">
                <span className="font-medium text-[#1f1f1f]">Your answer:</span> {evaluation.user_transcript}
              </p>

              <div className="mt-3 flex flex-wrap items-center justify-between gap-2 border-t border-[#e6e6e6] pt-3">
                <span className="font-mono-num text-xs text-[#666666]">
                  Needs review: {reviewPct.toFixed(1)}%
                </span>
                <button
                  type="button"
                  onClick={() => onJumpTo(evaluation.jump_to_sec)}
                  className="inline-flex items-center gap-1.5 rounded-full bg-[#141414] px-3.5 py-1.5 text-xs font-medium text-white shadow-[inset_0_1px_0_rgba(255,255,255,0.3)] hover:bg-[#2a2c33]"
                >
                  <RotateCcw className="h-3.5 w-3.5" />
                  Jump to {formatTime(evaluation.jump_to_sec)}
                </button>
              </div>
            </motion.div>
          )}
        </div>
      )}

      {attempts.length > 0 && (
        <div className="border-t border-[#f0f0f0] pt-3">
          <p className="mb-2 text-xs font-medium text-[#666666]">Recent attempts</p>
          <div className="max-h-36 space-y-1.5 overflow-y-auto pr-1">
            {attempts.slice(0, 5).map((a) => (
              <div
                key={a.id}
                className="flex items-center justify-between gap-2 rounded-lg border border-[#f0f0f0] bg-[#fcfcfc] px-2.5 py-1.5 text-xs"
              >
                <span className="truncate text-[#3d3d3d]">{a.user_transcript}</span>
                <span
                  className={`shrink-0 rounded-full border px-2 py-0.5 text-[10px] font-medium capitalize ${
                    VERDICT_STYLE[a.verdict] ?? "border-[#e6e6e6] bg-white text-[#525252]"
                  }`}
                >
                  {a.verdict}
                </span>
              </div>
            ))}
          </div>
        </div>
      )}
    </div>
  );
}
