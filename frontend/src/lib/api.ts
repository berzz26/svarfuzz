export interface Lecture {
  id: string;
  title: string;
  source_type: "youtube" | "upload";
  source_url: string;
  video_path: string;
  language: string;
  duration_sec: number;
  slide_count: number;
  status: "queued" | "ingesting" | "ready" | "failed";
  error_msg: string;
  created_at: string;
  updated_at: string;
}

export interface Slide {
  id: number;
  lecture_id: string;
  slide_index: number;
  start_sec: number;
  end_sec: number;
  image_path: string;
  image_url: string;
  ocr_markdown: string;
  transcript_text: string;
  combined_text: string;
  created_at: string;
}

export interface SearchResult extends Slide {
  similarity: number;
}

export interface ProgressEvent {
  lecture_id: string;
  stage: string;
  percent: number;
  message: string;
  slide_index?: number;
  total_slides?: number;
}

export interface ExplainResponse {
  slide_id: number;
  language: string;
  explanation_text: string;
  audio_url: string;
  cached: boolean;
}

export interface DrillQuestion {
  slide_id: number;
  slide_index: number;
  start_sec: number;
  end_sec: number;
  image_url: string;
  question: string;
  expected_points: string;
  question_audio_url: string;
}

export interface DrillEvaluation {
  attempt_id: number;
  slide_id: number;
  slide_index: number;
  jump_to_sec: number;
  user_transcript: string;
  verdict: "mastered" | "partial" | "missed" | string;
  confidence: number;
  probabilities: Record<string, number>;
  needs_review_prob: number;
  prism_latency_ms: number;
}

export interface DrillAttempt {
  id: number;
  lecture_id: string;
  slide_id: number;
  question: string;
  expected_points: string;
  user_transcript: string;
  prism_probs_json: Record<string, number>;
  verdict: string;
  created_at: string;
}

export const TUTOR_LANGUAGES = [
  { code: "hi-IN", label: "Hinglish" },
  { code: "gu-IN", label: "Gujlish" },
  { code: "ta-IN", label: "Tanglish" },
  { code: "mr-IN", label: "Marathi" },
  { code: "en-IN", label: "English" },
] as const;

export function formatTime(sec: number): string {
  const s = Math.max(0, Math.floor(sec));
  const mins = Math.floor(s / 60);
  const rem = s % 60;
  return `${String(mins).padStart(2, "0")}:${String(rem).padStart(2, "0")}`;
}

async function parseJSON<T>(res: Response): Promise<T> {
  if (!res.ok) {
    let msg = `HTTP ${res.status}`;
    try {
      const err = (await res.json()) as { error?: string };
      if (err.error) msg = err.error;
    } catch {
      // ignore non-json error bodies
    }
    throw new Error(msg);
  }
  return (await res.json()) as T;
}

export async function checkHealth(): Promise<boolean> {
  try {
    const res = await fetch("/api/health");
    return res.ok;
  } catch {
    return false;
  }
}

export async function listLectures(): Promise<Lecture[]> {
  const data = await parseJSON<{ lectures: Lecture[] }>(await fetch("/api/lectures"));
  return data.lectures ?? [];
}

export async function getLecture(id: string): Promise<Lecture> {
  return parseJSON<Lecture>(await fetch(`/api/lectures/${encodeURIComponent(id)}`));
}

export async function listSlides(lectureId: string): Promise<Slide[]> {
  const data = await parseJSON<{ slides: Slide[] }>(
    await fetch(`/api/lectures/${encodeURIComponent(lectureId)}/slides`),
  );
  return data.slides ?? [];
}

export async function ingestYouTube(youtubeUrl: string, title: string, language: string): Promise<{ lecture_id: string }> {
  const res = await fetch("/api/lectures/ingest", {
    method: "POST",
    headers: { "Content-Type": "application/json" },
    body: JSON.stringify({ youtube_url: youtubeUrl, title, language }),
  });
  return parseJSON<{ lecture_id: string }>(res);
}

export async function ingestUpload(file: File, title: string, language: string): Promise<{ lecture_id: string }> {
  const fd = new FormData();
  fd.append("file", file);
  if (title.trim()) fd.append("title", title.trim());
  fd.append("language", language);
  const res = await fetch("/api/lectures/ingest", {
    method: "POST",
    body: fd,
  });
  return parseJSON<{ lecture_id: string }>(res);
}

export function subscribeEvents(
  lectureId: string,
  onEvent: (ev: ProgressEvent) => void,
  onError?: () => void,
): () => void {
  const es = new EventSource(`/api/lectures/${encodeURIComponent(lectureId)}/events`);
  es.onmessage = (msg) => {
    try {
      const ev = JSON.parse(msg.data) as ProgressEvent;
      onEvent(ev);
      if (ev.stage === "ready" || ev.stage === "failed") {
        es.close();
      }
    } catch {
      // ignore malformed keepalive
    }
  };
  es.onerror = () => {
    if (onError) onError();
    es.close();
  };
  return () => es.close();
}

export async function searchLecture(lectureId: string, query: string, limit = 5): Promise<SearchResult[]> {
  const res = await fetch(`/api/lectures/${encodeURIComponent(lectureId)}/search`, {
    method: "POST",
    headers: { "Content-Type": "application/json" },
    body: JSON.stringify({ query, limit }),
  });
  const data = await parseJSON<{ results: SearchResult[] }>(res);
  return data.results ?? [];
}

export async function explainSlide(slideId: number, language: string): Promise<ExplainResponse> {
  const res = await fetch(`/api/slides/${slideId}/explain`, {
    method: "POST",
    headers: { "Content-Type": "application/json" },
    body: JSON.stringify({ language }),
  });
  return parseJSON<ExplainResponse>(res);
}

export async function generateDrillQuestion(
  lectureId: string,
  slideId: number,
  language: string,
): Promise<DrillQuestion> {
  const res = await fetch(`/api/lectures/${encodeURIComponent(lectureId)}/drill/question`, {
    method: "POST",
    headers: { "Content-Type": "application/json" },
    body: JSON.stringify({ slide_id: slideId, language }),
  });
  return parseJSON<DrillQuestion>(res);
}

export async function evaluateDrillText(payload: {
  slide_id: number;
  question: string;
  expected_points: string;
  answer_text: string;
  language: string;
}): Promise<DrillEvaluation> {
  const res = await fetch("/api/drill/evaluate", {
    method: "POST",
    headers: { "Content-Type": "application/json" },
    body: JSON.stringify(payload),
  });
  return parseJSON<DrillEvaluation>(res);
}

export async function evaluateDrillAudio(payload: {
  slide_id: number;
  question: string;
  expected_points: string;
  language: string;
  audioBlob: Blob;
}): Promise<DrillEvaluation> {
  const fd = new FormData();
  fd.append("slide_id", String(payload.slide_id));
  fd.append("question", payload.question);
  fd.append("expected_points", payload.expected_points);
  fd.append("language", payload.language);
  fd.append("audio", payload.audioBlob, "answer.webm");
  const res = await fetch("/api/drill/evaluate", {
    method: "POST",
    body: fd,
  });
  return parseJSON<DrillEvaluation>(res);
}

export async function listDrillAttempts(lectureId: string): Promise<DrillAttempt[]> {
  const data = await parseJSON<{ attempts: DrillAttempt[] }>(
    await fetch(`/api/lectures/${encodeURIComponent(lectureId)}/drill/attempts`),
  );
  return data.attempts ?? [];
}
