# svarfuzz — Slide-Aware Technical Lecture Drill Engine

**Built for the Sarvam Year-End Hackathon (Learn a New Skill Track · Dec 25–30, 2026)**

`svarfuzz` turns long-form technical YouTube lectures and local `.mp4` recordings into an interactive, voice-driven study studio. Unlike generic transcript-to-quiz wrappers, `svarfuzz` extracts **only the frames where a slide, whiteboard, or code editor changes**, batches them into **one multi-page PDF** for **Sarvam Vision** OCR, indexes both visual OCR and spoken transcripts in **PostgreSQL (`pgvector` HNSW)**, explains concepts in code-mixed Indian languages, and grades spoken recall with **Sarvam Prism** calibrated probabilities before jumping you right back to the timestamp you missed.

---

## Architecture

```mermaid
flowchart LR
  A["YouTube URL / .mp4"] --> B["yt-dlp + FFmpeg Scene Detection"]
  B --> C["Pre-filtered Slide PNG/JPGs"]
  C --> D["1 Multi-Page PDF Batch"]
  D --> E["Sarvam Vision Doc AI (OCR)"]
  B --> F["16kHz Audio Chunks"]
  F --> G["Saaras v4 STT (codemix)"]
  E --> H["Sarvam Embeddings (768-dim)"]
  G --> H
  H --> I["PostgreSQL 16 + pgvector (HNSW)"]
  I --> J["React + TypeScript + torana-design Studio"]
  J --> K["Sarvam 105B + Bulbul v4 Flash (Regional Tutor)"]
  J --> L["Voice Drill -> Saaras v4 -> Sarvam Prism (/v2/systemone)"]
```

---

## 6 Sarvam Products Integrated

| Product | Endpoint / Model | Role in `svarfuzz` |
| :--- | :--- | :--- |
| **Sarvam Vision (Doc AI)** | `POST /doc-ai/v1/job/parse` | Single-PDF batch OCR extracting code blocks, equations, and structured Markdown from pre-filtered changed slides. |
| **Saaras v4 (STT)** | `POST /speech-to-text` (`codemix`) | Transcribes lecture audio per slide window and transcribes student voice answers in the Drill studio. |
| **Sarvam Embeddings** | `POST /v2/embeddings` (`embeddinggemma-2`) | Generates 768-dim unit vectors over combined OCR + transcript chunks for `pgvector` HNSW timestamp search. |
| **Sarvam 105B** | `POST /v2/chat/completions` (`sarvam-105b`) | Generates natural code-mixed explanations (Hinglish / Gujlish / Tanglish / Marathi / English) preserving English CS terms, plus active-recall drill questions. |
| **Bulbul v4 Flash (TTS)** | `POST /text-to-speech` (`bulbul:v4-flash`) | Speaks regional tutor explanations and drill questions aloud (cached on disk for zero-credit replays). |
| **Sarvam Prism** | `POST /v2/systemone` (`sarvam-prism`) | Returns calibrated System-1 probabilities (`mastered` / `partial` / `missed`) + `needs_review` score in ~50ms to drive timestamp jump-back. |

---

## Quickstart

### Prerequisites
- Go `1.22+`, Node `20+`, Docker, `ffmpeg`, `ffprobe`, `yt-dlp`

### 1. Start PostgreSQL 16 + `pgvector`
```bash
docker compose -f deploy/docker-compose.yml up -d
```

### 2. Configure Environment
```bash
cp .env.example .env
# Add your SARVAM_API_KEY in .env (untracked)
```

### 3. Build Frontend & Go Backend
```bash
cd frontend && npm install && npm run build && cd ..
cd backend && go build -o bin/server ./cmd/server && go build -o bin/seed ./cmd/seed && cd ..
```

### 4. Seed Demo Lecture (optional)
```bash
./backend/bin/seed
```

### 5. Run Single-Process Production Server
```bash
./backend/bin/server --addr=0.0.0.0:8090 --web-dir=frontend/dist
```

Open `http://127.0.0.1:8090` (or your Tailscale IP `http://<tailscale-ip>:8090`).

> **Tip for Browser Microphone over Tailscale:** Chrome blocks `getUserMedia` on plain HTTP non-localhost URLs. Run `tailscale serve --bg 8090` to expose `svarfuzz` over automatic Tailscale HTTPS.

---

## Repo Layout

```text
svarfuzz/
├── deploy/docker-compose.yml   # Local pgvector/pg16 container (127.0.0.1:5436)
├── backend/
│   ├── cmd/server/             # Single-process Go REST + SSE + SPA server
│   ├── cmd/ingest/             # CLI lecture ingester (--url / --file)
│   ├── cmd/seed/               # Real-voiced 4-slide Raft Consensus demo seeder
│   ├── cmd/smoke/              # 6-product Sarvam API connectivity test
│   └── internal/
│       ├── api/                # REST, SSE broker, search, regional tutor, Prism drill
│       ├── config/             # .env configuration loader
│       ├── ingest/             # yt-dlp, FFmpeg scene extractor, pure-Go PDF bundler
│       ├── sarvam/             # Plain net/http clients for all 6 Sarvam products
│       └── storage/            # pgx/v5 repository + pgvector HNSW SQL migrations
├── frontend/                   # React + TypeScript + Vite + Tailwind v4 (torana-design)
└── scripts/check-embargo.sh    # Pre-commit secret & embargo leak guard
```

---

## Verification & CLI Tools

```bash
# Run 6-product Sarvam API smoke test
./backend/bin/smoke

# Ingest any YouTube technical lecture or local .mp4 via CLI
./backend/bin/ingest --url="https://www.youtube.com/watch?v=..." --lang=en-IN

# Run backend unit tests
cd backend && go test -v ./...
```
